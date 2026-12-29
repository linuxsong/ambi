package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

var (
	errDuplicateFileDialogCallback  = errors.New("core: duplicate file dialog platform callback")
	errFilePanelClosingWithoutCause = errors.New("core: file panel closing without cancel cause")
	errDuplicateFileDialogResolve   = errors.New("core: duplicate or stale PendingFileDialog resolve")
	errMismatchedFileDialogResolve  = errors.New("core: PendingFileDialog resolve kind mismatch")
)

// OpenFileOptions configures an asynchronous file or directory open dialog.
type OpenFileOptions struct {
	Title           string
	Multiple        bool
	Directories     bool     // desktop path-backed directory handles (Size==-1, OpenRead/OpenWrite->ErrUnsupported)
	AllowedSuffixes []string // normalized to lowercase ".ext"; empty allows all
	Parent          *Window  // nil -> app-level modal panel (Cx defaults nil to cx.win when window-scoped)
}

// SaveFileOptions configures an asynchronous file save dialog.
type SaveFileOptions struct {
	Title           string
	Name            string   // single-segment basename (forbids NUL, '/', '\', ".", ".."; allows "report..v2.csv")
	Directory       string   // initial directory (forbids NUL)
	AllowedSuffixes []string // normalized to lowercase ".ext"
	Parent          *Window
}

type fileDialogKind uint8

const (
	fileDialogOpen fileDialogKind = iota + 1
	fileDialogSave
)

type filePanelState uint8

const (
	filePanelOpen filePanelState = iota
	filePanelClosing
	filePanelClosed
)

type filePanelCancelCause int32

const (
	cancelNone filePanelCancelCause = iota
	cancelByCtx
	cancelByParentClose
	cancelByOwnerDead
	cancelByAppClose
)

type activeFilePanel struct {
	app         *App
	parentWin   *Window
	ownerWin    *Window
	ownerSlot   *componentSlot
	ownerNodeID NodeID
	callerCtx   context.Context
	panelCtx    context.Context
	cancelPanel context.CancelFunc
	stopWatch   func() bool

	appOpenDone func([]FileHandle, error)
	appSaveDone func(FileHandle, error)
	cxOpenDone  func(*Cx, []FileHandle, error)
	cxSaveDone  func(*Cx, FileHandle, error)

	cancelCause atomic.Int32
	kind        fileDialogKind
	state       filePanelState
	isCx        bool
	cbDone      atomic.Bool
}

func (e *activeFilePanel) effectiveCancelCause() filePanelCancelCause {
	if e == nil {
		return cancelNone
	}
	if c := filePanelCancelCause(e.cancelCause.Load()); c != cancelNone {
		return c
	}
	if e.callerCtx != nil && e.callerCtx.Err() != nil {
		return cancelByCtx
	}
	if e.panelCtx != nil && e.panelCtx.Err() != nil {
		return cancelByCtx
	}
	return cancelNone
}

func (e *activeFilePanel) wakeWindows() {
	if e == nil {
		return
	}
	if e.parentWin != nil && e.parentWin.app == e.app && !e.parentWin.async.closedAtomic.Load() {
		e.parentWin.wakeOnNeedsFrame()
	}
	if e.ownerWin != nil && e.ownerWin != e.parentWin && e.ownerWin.app == e.app && !e.ownerWin.async.closedAtomic.Load() {
		e.ownerWin.wakeOnNeedsFrame()
	}
}

type stubFileDialogEntry struct {
	files []FileHandle
	err   error
}

type headlessFileDialogStub struct {
	openQueue []stubFileDialogEntry
	saveQueue []stubFileDialogEntry
	hold      bool
	pending   []*pendingHeadlessFileDialog
	requests  []corebridge.FileDialogRequestDTO
}

type pendingHeadlessFileDialog struct {
	app     *App
	entry   *activeFilePanel
	req     corebridge.FileDialogRequestDTO
	settled bool
}

func cloneFileDialogRequestDTO(req corebridge.FileDialogRequestDTO) corebridge.FileDialogRequestDTO {
	out := req
	out.AllowedSuffixes = slices.Clone(req.AllowedSuffixes)
	return out
}

func (p *pendingHeadlessFileDialog) Request() corebridge.FileDialogRequestDTO {
	if p == nil {
		return corebridge.FileDialogRequestDTO{}
	}
	return cloneFileDialogRequestDTO(p.req)
}

func (p *pendingHeadlessFileDialog) Canceled() bool {
	if p == nil || p.entry == nil {
		return false
	}
	if p.entry.state == filePanelClosed {
		return p.entry.cancelCause.Load() != int32(cancelNone)
	}
	return p.entry.effectiveCancelCause() != cancelNone
}

func (p *pendingHeadlessFileDialog) detachPending() {
	if p == nil || p.app == nil || p.app.fileDialogStub == nil {
		return
	}
	stub := p.app.fileDialogStub
	if idx := slices.Index(stub.pending, p); idx >= 0 {
		stub.pending = slices.Delete(stub.pending, idx, idx+1)
	}
}

func (p *pendingHeadlessFileDialog) valid() bool {
	return p != nil && p.app != nil && p.entry != nil
}

func (p *pendingHeadlessFileDialog) ResolveOpen(files []any, err error) bool {
	if !p.valid() {
		return false
	}
	checkWindowRunAllowed(p.app, nil, "PendingFileDialog.ResolveOpen")
	if p.entry.kind != fileDialogOpen {
		if p.app.canAcceptWindow() {
			p.app.recordAppError(errMismatchedFileDialogResolve)
		}
		return false
	}
	if p.settled || !p.app.canAcceptWindow() {
		if p.app.canAcceptWindow() {
			p.app.recordAppError(errDuplicateFileDialogResolve)
		}
		return false
	}
	p.settled = true
	p.detachPending()
	handles := extractBridgeFileHandles(files)
	p.app.onFileDialogStreamCallback(p.entry, handles, err)
	return true
}

func (p *pendingHeadlessFileDialog) ResolveSave(file any, err error) bool {
	if !p.valid() {
		return false
	}
	checkWindowRunAllowed(p.app, nil, "PendingFileDialog.ResolveSave")
	if p.entry.kind != fileDialogSave {
		if p.app.canAcceptWindow() {
			p.app.recordAppError(errMismatchedFileDialogResolve)
		}
		return false
	}
	if p.settled || !p.app.canAcceptWindow() {
		if p.app.canAcceptWindow() {
			p.app.recordAppError(errDuplicateFileDialogResolve)
		}
		return false
	}
	p.settled = true
	p.detachPending()
	var handles []FileHandle
	if h, ok := extractBridgeFileHandle(file); ok {
		handles = []FileHandle{h}
	}
	p.app.onFileDialogStreamCallback(p.entry, handles, err)
	return true
}

func (p *pendingHeadlessFileDialog) CompleteNativeClose() {
	if !p.valid() {
		return
	}
	checkWindowRunAllowed(p.app, nil, "PendingFileDialog.CompleteNativeClose")
	if p.settled {
		return
	}
	p.settled = true
	p.detachPending()
	p.app.onFileDialogStreamCallback(p.entry, nil, nil)
}

func extractBridgeFileHandle(v any) (FileHandle, bool) {
	h, ok := v.(FileHandle)
	if !ok || isNilFileHandle(h) {
		return nil, false
	}
	return h, true
}

func extractBridgeFileHandles(raw []any) []FileHandle {
	if len(raw) == 0 {
		return nil
	}
	out := make([]FileHandle, 0, len(raw))
	for _, item := range raw {
		if h, ok := extractBridgeFileHandle(item); ok {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateInboundFilePath(p string, requireAbs bool) (string, bool) {
	if p == "" || strings.IndexByte(p, 0) >= 0 {
		return "", false
	}
	if requireAbs && !filepath.IsAbs(p) {
		return "", false
	}
	return filepath.Clean(p), true
}

func validateInboundStreamHandles(handles []FileHandle) ([]FileHandle, error) {
	unique := dedupFileHandles(handles)
	var valErr error
	if rec := callRecover(func() {
		for _, h := range unique {
			if p := h.Path(); p != "" && strings.IndexByte(p, 0) >= 0 {
				valErr = fmt.Errorf("%w: file handle path contains NUL byte", ErrInvalidInput)
				return
			}
		}
	}); rec != nil {
		return nil, fmt.Errorf("%w: file handle Path panicked: %v", ErrInvalidInput, rec)
	}
	if valErr != nil {
		return nil, valErr
	}
	return unique, nil
}

func normalizeFileDialogSuffixes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if item == "" || containsNUL(item) || strings.ContainsAny(item, "/\\*? \t\r\n") {
			return nil, fmt.Errorf("%w: invalid allowed suffix %q", ErrInvalidInput, item)
		}
		ext := strings.ToLower(item)
		if ext[0] != '.' {
			ext = "." + ext
		}
		if len(ext) < 2 || strings.Trim(ext, ".") == "" {
			return nil, fmt.Errorf("%w: invalid allowed suffix %q", ErrInvalidInput, item)
		}
		if _, dup := seen[ext]; dup {
			continue
		}
		seen[ext] = struct{}{}
		out = append(out, ext)
	}
	return out, nil
}

func validateSaveFileName(name string) error {
	if name == "" {
		return nil
	}
	if containsNUL(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("%w: invalid save file name %q", ErrInvalidInput, name)
	}
	return nil
}

func (a *App) ensureFileDialogStub() *headlessFileDialogStub {
	if a.fileDialogStub == nil {
		a.fileDialogStub = &headlessFileDialogStub{}
	}
	return a.fileDialogStub
}

func (a *App) hasUnownedModalFilePanel() bool {
	if a == nil {
		return false
	}
	for _, e := range a.filePanels {
		if e != nil && e.state != filePanelClosed && e.parentWin == nil {
			return true
		}
	}
	return false
}

func (a *App) hasActiveFilePanelForParent(parent *Window) bool {
	if a == nil || parent == nil {
		return false
	}
	for _, e := range a.filePanels {
		if e != nil && e.state != filePanelClosed && e.parentWin == parent {
			return true
		}
	}
	return false
}

func (a *App) hasConflictingFilePanel(parent *Window) bool {
	if a == nil || len(a.filePanels) == 0 {
		return false
	}
	if parent == nil {
		for _, e := range a.filePanels {
			if e != nil && e.state != filePanelClosed {
				return true
			}
		}
		return false
	}
	return a.hasUnownedModalFilePanel() || a.hasActiveFilePanelForParent(parent)
}

func (w *Window) isBlockedByModalFilePanel() bool {
	if w == nil || w.app == nil {
		return false
	}
	return w.app.hasUnownedModalFilePanel() || w.app.hasActiveFilePanelForParent(w)
}

func (a *App) removeFilePanel(target *activeFilePanel) {
	if a == nil || target == nil {
		return
	}
	if idx := slices.Index(a.filePanels, target); idx >= 0 {
		a.filePanels = slices.Delete(a.filePanels, idx, idx+1)
	}
}

// OpenFiles opens a native or headless file/directory selection dialog.
// Inbound handles delivered to done are Caller-Owned (D4470).
func (a *App) OpenFiles(ctx context.Context, opts OpenFileOptions, done func(files []FileHandle, err error)) {
	checkWindowRunAllowed(a, nil, "App.OpenFiles")
	if done == nil || a == nil || !a.canAcceptWindow() {
		return
	}
	a.startFileDialog(fileDialogStartSpec{
		kind:        fileDialogOpen,
		openOpts:    opts,
		callerCtx:   normalizeCallerCtx(ctx, context.Background()),
		appOpenDone: done,
	})
}

// SaveFile opens a native or headless save-file dialog.
// The inbound handle delivered to done is Caller-Owned (D4470).
func (a *App) SaveFile(ctx context.Context, opts SaveFileOptions, done func(file FileHandle, err error)) {
	checkWindowRunAllowed(a, nil, "App.SaveFile")
	if done == nil || a == nil || !a.canAcceptWindow() {
		return
	}
	a.startFileDialog(fileDialogStartSpec{
		kind:        fileDialogSave,
		saveOpts:    opts,
		callerCtx:   normalizeCallerCtx(ctx, context.Background()),
		appSaveDone: done,
	})
}

// OpenFiles opens a file/directory selection dialog scoped to cx's owner.
// When opts.Parent is nil and cx is window-scoped, opts.Parent defaults to cx's window.
// Inbound handles delivered to done are Caller-Owned (D4470).
func (cx *Cx) OpenFiles(ctx context.Context, opts OpenFileOptions, done func(cx *Cx, files []FileHandle, err error)) {
	app, pipe := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, pipe, "Cx.OpenFiles")
	if done == nil || cx == nil || cx.offline != nil || app == nil || !app.canAcceptWindow() {
		return
	}
	ownerWin := cx.win
	if ownerWin != nil && ownerWin.isAsyncUnavailable() {
		return
	}
	ownerNodeID, ownerSlot, ok := resolveAsyncOwner(cx, ownerWin)
	if !ok {
		return
	}
	if opts.Parent == nil && ownerWin != nil {
		opts.Parent = ownerWin
	}
	fallbackCtx := context.Background()
	if ownerWin != nil {
		fallbackCtx = ownerWin.async.ensureCtx()
	}
	app.startFileDialog(fileDialogStartSpec{
		kind:        fileDialogOpen,
		openOpts:    opts,
		ownerWin:    ownerWin,
		ownerSlot:   ownerSlot,
		ownerNodeID: ownerNodeID,
		isCx:        true,
		callerCtx:   normalizeCallerCtx(ctx, fallbackCtx),
		cxOpenDone:  done,
	})
}

// SaveFile opens a save-file dialog scoped to cx's owner.
// When opts.Parent is nil and cx is window-scoped, opts.Parent defaults to cx's window.
// The inbound handle delivered to done is Caller-Owned (D4470).
func (cx *Cx) SaveFile(ctx context.Context, opts SaveFileOptions, done func(cx *Cx, file FileHandle, err error)) {
	app, pipe := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, pipe, "Cx.SaveFile")
	if done == nil || cx == nil || cx.offline != nil || app == nil || !app.canAcceptWindow() {
		return
	}
	ownerWin := cx.win
	if ownerWin != nil && ownerWin.isAsyncUnavailable() {
		return
	}
	ownerNodeID, ownerSlot, ok := resolveAsyncOwner(cx, ownerWin)
	if !ok {
		return
	}
	if opts.Parent == nil && ownerWin != nil {
		opts.Parent = ownerWin
	}
	fallbackCtx := context.Background()
	if ownerWin != nil {
		fallbackCtx = ownerWin.async.ensureCtx()
	}
	app.startFileDialog(fileDialogStartSpec{
		kind:        fileDialogSave,
		saveOpts:    opts,
		ownerWin:    ownerWin,
		ownerSlot:   ownerSlot,
		ownerNodeID: ownerNodeID,
		isCx:        true,
		callerCtx:   normalizeCallerCtx(ctx, fallbackCtx),
		cxSaveDone:  done,
	})
}

type fileDialogStartSpec struct {
	kind        fileDialogKind
	openOpts    OpenFileOptions
	saveOpts    SaveFileOptions
	ownerWin    *Window
	ownerSlot   *componentSlot
	ownerNodeID NodeID
	isCx        bool
	callerCtx   context.Context
	appOpenDone func([]FileHandle, error)
	appSaveDone func(FileHandle, error)
	cxOpenDone  func(*Cx, []FileHandle, error)
	cxSaveDone  func(*Cx, FileHandle, error)
}

func (s fileDialogStartSpec) parentWin() *Window {
	if s.kind == fileDialogSave {
		return s.saveOpts.Parent
	}
	return s.openOpts.Parent
}

func (s fileDialogStartSpec) validateOptions() (corebridge.FileDialogRequestDTO, error) {
	var parentID uint64
	if pw := s.parentWin(); pw != nil {
		parentID = pw.id
	}
	if s.kind == fileDialogOpen {
		if containsNUL(s.openOpts.Title) {
			return corebridge.FileDialogRequestDTO{}, fmt.Errorf("%w: file dialog title contains NUL byte", ErrInvalidInput)
		}
		suffixes, err := normalizeFileDialogSuffixes(s.openOpts.AllowedSuffixes)
		if err != nil {
			return corebridge.FileDialogRequestDTO{}, err
		}
		return corebridge.FileDialogRequestDTO{
			Kind:            "open",
			Title:           s.openOpts.Title,
			Multiple:        s.openOpts.Multiple,
			Directories:     s.openOpts.Directories,
			AllowedSuffixes: suffixes,
			ParentWindowID:  parentID,
		}, nil
	}
	if containsNUL(s.saveOpts.Title, s.saveOpts.Directory) {
		return corebridge.FileDialogRequestDTO{}, fmt.Errorf("%w: file dialog option contains NUL byte", ErrInvalidInput)
	}
	if err := validateSaveFileName(s.saveOpts.Name); err != nil {
		return corebridge.FileDialogRequestDTO{}, err
	}
	suffixes, err := normalizeFileDialogSuffixes(s.saveOpts.AllowedSuffixes)
	if err != nil {
		return corebridge.FileDialogRequestDTO{}, err
	}
	return corebridge.FileDialogRequestDTO{
		Kind:            "save",
		Title:           s.saveOpts.Title,
		Name:            s.saveOpts.Name,
		Directory:       s.saveOpts.Directory,
		AllowedSuffixes: suffixes,
		ParentWindowID:  parentID,
	}, nil
}

func (a *App) startFileDialog(spec fileDialogStartSpec) {
	if !ffiOutboundAllowed() {
		return
	}
	parentWin := spec.parentWin()
	validParent := parentWin
	if validParent != nil && (validParent.app != a || validParent.closed) {
		validParent = nil
	}
	entry := &activeFilePanel{
		app:         a,
		kind:        spec.kind,
		state:       filePanelOpen,
		parentWin:   validParent,
		ownerWin:    spec.ownerWin,
		ownerSlot:   spec.ownerSlot,
		ownerNodeID: spec.ownerNodeID,
		isCx:        spec.isCx,
		callerCtx:   spec.callerCtx,
		appOpenDone: spec.appOpenDone,
		appSaveDone: spec.appSaveDone,
		cxOpenDone:  spec.cxOpenDone,
		cxSaveDone:  spec.cxSaveDone,
	}

	// Pre-canceled context strictly takes precedence over Parent and option validation.
	if spec.callerCtx.Err() != nil {
		a.postFileDialogImmediateResult(entry, ErrCanceled)
		return
	}
	if parentWin != nil && (parentWin.app != a || parentWin.closed) {
		a.postFileDialogImmediateResult(entry, fmt.Errorf("%w: invalid or closed file dialog parent window", ErrInvalidInput))
		return
	}
	reqDTO, err := spec.validateOptions()
	if err != nil {
		a.postFileDialogImmediateResult(entry, err)
		return
	}
	if a.hasConflictingFilePanel(parentWin) {
		a.postFileDialogImmediateResult(entry, ErrUnavailable)
		return
	}

	// Reserve slot and bind AfterFunc BEFORE any reentrant modal interruption.
	panelCtx, cancelPanel := context.WithCancel(spec.callerCtx)
	entry.panelCtx = panelCtx
	entry.cancelPanel = cancelPanel
	a.filePanels = append(a.filePanels, entry)
	entry.stopWatch = context.AfterFunc(spec.callerCtx, func() {
		entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByCtx))
		cancelPanel()
		a.postExternal(func() {
			a.markFilePanelClosingOnUI(entry, cancelByCtx)
		})
		entry.wakeWindows()
	})

	handedOff := false
	defer func() {
		if handedOff {
			return
		}
		entry.state = filePanelClosed
		if entry.stopWatch != nil {
			entry.stopWatch()
			entry.stopWatch = nil
		}
		entry.cancelPanel()
		a.removeFilePanel(entry)
	}()

	a.interruptWindowsForModalFilePanel(parentWin)

	if cause := a.recheckFilePanelBeforeLaunch(entry); cause != cancelNone {
		entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cause))
		entry.state = filePanelClosed
		if entry.stopWatch != nil {
			entry.stopWatch()
			entry.stopWatch = nil
		}
		entry.cancelPanel()
		a.removeFilePanel(entry)
		handedOff = true
		if a.canAcceptWindow() && cause != cancelByAppClose {
			a.postFileDialogImmediateResult(entry, ErrCanceled)
		}
		return
	}

	a.launchFileDialogBackend(entry, reqDTO)
	handedOff = true
}

func (a *App) recheckFilePanelBeforeLaunch(entry *activeFilePanel) filePanelCancelCause {
	if cause := entry.effectiveCancelCause(); cause != cancelNone {
		return cause
	}
	if !a.canAcceptWindow() || !ffiOutboundAllowed() {
		return cancelByAppClose
	}
	if entry.parentWin != nil && entry.parentWin.closed {
		return cancelByParentClose
	}
	if entry.isCx && !a.isFileDialogOwnerLive(entry) {
		return cancelByOwnerDead
	}
	if entry.state != filePanelOpen {
		a.recordAppError(errFilePanelClosingWithoutCause)
		return cancelByCtx
	}
	return cancelNone
}

func (a *App) interruptWindowsForModalFilePanel(parentWin *Window) {
	if parentWin != nil {
		parentWin.interruptForModalFilePanel()
		return
	}
	for _, w := range slices.Clone(a.windows) {
		if w == nil || w.closed {
			continue
		}
		w.interruptForModalFilePanel()
	}
}

func (w *Window) interruptForModalFilePanel() {
	if w == nil || w.closed {
		return
	}
	w.bumpActiveEditPasteEpoch()
	w.input.extOutPending = externalDragOutPending{}
	if w.input.flush.phase == flushRunning {
		w.input.retireForFlushAbort()
		w.wakeIfPendingDeferredWork()
		return
	}
	extNeedWake := w.input.retireExternalDragNoWake(deliveryNotify, true)
	w.input.retireAll(deliveryNotify)
	w.flushPostAndPendingAtSafeExit()
	if extNeedWake && !w.hidden && !w.closed {
		w.input.wakeIfNeeded(true)
	}
}

func (a *App) launchFileDialogBackend(entry *activeFilePanel, reqDTO corebridge.FileDialogRequestDTO) {
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		a.abortFilePanelSilently(entry)
		return
	case outboundHeadless:
		a.dispatchHeadlessFileDialog(entry, reqDTO)
		return
	case outboundNative:
	}
	var platParent platform.Window
	if entry.parentWin != nil {
		pw, wpermit := entry.parentWin.acquireWindowOutbound()
		if wpermit == outboundAborted {
			a.abortFilePanelSilently(entry)
			return
		}
		if wpermit == outboundNative {
			platParent = pw
		}
	}
	if entry.kind == fileDialogOpen {
		platOpts := platform.OpenOptions{
			Title:           reqDTO.Title,
			Multiple:        reqDTO.Multiple,
			Directories:     reqDTO.Directories,
			AllowedSuffixes: slices.Clone(reqDTO.AllowedSuffixes),
			Parent:          platParent,
			Appearance:      platform.WindowAppearanceSystem,
		}
		if reqDTO.Directories {
			plat.OpenFiles(entry.panelCtx, platOpts, func(paths []string, err error) {
				a.onFileDialogOpenPathsCallback(entry, paths, err)
			})
			return
		}
		if stream, ok := plat.(platform.StreamFileDialogs); ok {
			stream.OpenFileHandles(entry.panelCtx, platOpts, func(handles []platform.FileHandle, err error) {
				a.onFileDialogStreamCallback(entry, adaptFileHandles(handles), err)
			})
			return
		}
		plat.OpenFiles(entry.panelCtx, platOpts, func(paths []string, err error) {
			a.onFileDialogOpenPathsCallback(entry, paths, err)
		})
		return
	}

	platOpts := platform.SaveOptions{
		Title:           reqDTO.Title,
		Name:            reqDTO.Name,
		Directory:       reqDTO.Directory,
		AllowedSuffixes: slices.Clone(reqDTO.AllowedSuffixes),
		Parent:          platParent,
		Appearance:      platform.WindowAppearanceSystem,
	}
	if stream, ok := plat.(platform.StreamFileDialogs); ok {
		stream.SaveFileHandle(entry.panelCtx, platOpts, func(handle platform.FileHandle, err error) {
			var adapted []FileHandle
			if handle != nil && !isNilFileHandle(handle) {
				adapted = []FileHandle{handle}
			}
			a.onFileDialogStreamCallback(entry, adapted, err)
		})
		return
	}
	plat.SaveFile(entry.panelCtx, platOpts, func(path string, err error) {
		a.onFileDialogSavePathCallback(entry, path, err)
	})
}

func (a *App) abortFilePanelSilently(entry *activeFilePanel) {
	entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByAppClose))
	entry.state = filePanelClosed
	if entry.stopWatch != nil {
		entry.stopWatch()
		entry.stopWatch = nil
	}
	entry.cancelPanel()
	a.removeFilePanel(entry)
}

func (a *App) dispatchHeadlessFileDialog(entry *activeFilePanel, reqDTO corebridge.FileDialogRequestDTO) {
	stub := a.ensureFileDialogStub()
	stub.requests = append(stub.requests, cloneFileDialogRequestDTO(reqDTO))
	if entry.kind == fileDialogOpen && len(stub.openQueue) > 0 {
		item := stub.openQueue[0]
		stub.openQueue[0] = stubFileDialogEntry{}
		stub.openQueue = stub.openQueue[1:]
		a.onFileDialogStreamCallback(entry, item.files, item.err)
		return
	}
	if entry.kind == fileDialogSave && len(stub.saveQueue) > 0 {
		item := stub.saveQueue[0]
		stub.saveQueue[0] = stubFileDialogEntry{}
		stub.saveQueue = stub.saveQueue[1:]
		a.onFileDialogStreamCallback(entry, item.files, item.err)
		return
	}
	if stub.hold {
		stub.pending = append(stub.pending, &pendingHeadlessFileDialog{
			app:   a,
			entry: entry,
			req:   cloneFileDialogRequestDTO(reqDTO),
		})
		return
	}
	a.onFileDialogStreamCallback(entry, nil, ErrUnsupported)
}

func (a *App) claimFileDialogCallback(entry *activeFilePanel) bool {
	if entry.cbDone.CompareAndSwap(false, true) {
		return true
	}
	a.postExternal(func() {
		a.recordAppError(errDuplicateFileDialogCallback)
	})
	entry.wakeWindows()
	return false
}

func (a *App) postFileDialogOwnershipResult(entry *activeFilePanel, tr *inboundOwnership[[]FileHandle], resErr error) {
	postWithOwnership(
		a,
		nil,
		tr,
		closeFilesIgnoredErr,
		func(tok *inboundOwnership[[]FileHandle]) {
			a.onFilePanelPlatformDoneOnUI(entry, tok, resErr)
		},
		nil,
	)
	entry.wakeWindows()
}

func (a *App) onFileDialogStreamCallback(entry *activeFilePanel, handles []FileHandle, err error) {
	if !a.claimFileDialogCallback(entry) {
		return
	}
	tr := newInboundOwnership(handles)
	defer tr.releaseWith(closeFilesIgnoredErr)
	a.postFileDialogOwnershipResult(entry, tr, err)
}

func (a *App) onFileDialogOpenPathsCallback(entry *activeFilePanel, paths []string, err error) {
	if !a.claimFileDialogCallback(entry) {
		return
	}
	if entry.effectiveCancelCause() != cancelNone {
		tr := newInboundOwnership([]FileHandle(nil))
		defer tr.releaseWith(closeFilesIgnoredErr)
		a.postFileDialogOwnershipResult(entry, tr, ErrCanceled)
		return
	}
	if err != nil || len(paths) == 0 {
		tr := newInboundOwnership([]FileHandle(nil))
		defer tr.releaseWith(closeFilesIgnoredErr)
		a.postFileDialogOwnershipResult(entry, tr, err)
		return
	}
	handles, pathErr := buildLocalFileHandlesFromOpenPaths(paths)
	tr := newInboundOwnership(handles)
	defer tr.releaseWith(closeFilesIgnoredErr)
	a.postFileDialogOwnershipResult(entry, tr, pathErr)
}

func buildLocalFileHandlesFromOpenPaths(paths []string) ([]FileHandle, error) {
	handles := make([]FileHandle, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		clean, ok := validateInboundFilePath(raw, true)
		if !ok {
			closeFilesIgnoredErr(handles)
			return nil, fmt.Errorf("%w: invalid file dialog path %q", ErrInvalidInput, raw)
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		handles = append(handles, LocalFile(clean))
	}
	return handles, nil
}

func (a *App) onFileDialogSavePathCallback(entry *activeFilePanel, path string, err error) {
	if !a.claimFileDialogCallback(entry) {
		return
	}
	if entry.effectiveCancelCause() != cancelNone {
		tr := newInboundOwnership([]FileHandle(nil))
		defer tr.releaseWith(closeFilesIgnoredErr)
		a.postFileDialogOwnershipResult(entry, tr, ErrCanceled)
		return
	}
	// Check err != nil and legal user cancel (empty path with nil err) strictly before path validation.
	if err != nil || path == "" {
		tr := newInboundOwnership([]FileHandle(nil))
		defer tr.releaseWith(closeFilesIgnoredErr)
		a.postFileDialogOwnershipResult(entry, tr, err)
		return
	}
	clean, ok := validateInboundFilePath(path, true)
	if !ok {
		tr := newInboundOwnership([]FileHandle(nil))
		defer tr.releaseWith(closeFilesIgnoredErr)
		a.postFileDialogOwnershipResult(entry, tr, fmt.Errorf("%w: invalid file dialog save path %q", ErrInvalidInput, path))
		return
	}
	tr := newInboundOwnership([]FileHandle{LocalFile(clean)})
	defer tr.releaseWith(closeFilesIgnoredErr)
	a.postFileDialogOwnershipResult(entry, tr, nil)
}

func (a *App) postFileDialogImmediateResult(entry *activeFilePanel, err error) {
	a.postExternal(func() {
		if !a.canAcceptWindow() || !a.admitUserCallback() {
			return
		}
		a.deliverFileDialogResult(entry, nil, err)
	})
	entry.wakeWindows()
}

func (a *App) onFilePanelPlatformDoneOnUI(entry *activeFilePanel, tr *inboundOwnership[[]FileHandle], resErr error) {
	if a == nil || entry == nil || entry.state == filePanelClosed {
		return
	}
	// 1. Determine terminal cause BEFORE cleanup mutates panelCtx.
	prevState := entry.state
	cause := entry.effectiveCancelCause()
	if cause == cancelNone && prevState == filePanelClosing {
		a.recordAppError(errFilePanelClosingWithoutCause)
		cause = cancelByCtx
	}
	if cause == cancelNone && entry.isCx && !a.isFileDialogOwnerLive(entry) {
		cause = cancelByOwnerDead
	}
	if cause != cancelNone {
		entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cause))
	}

	// 2. Unconditionally settle Closed, stop watcher, cancel panelCtx, and release modality lock.
	entry.state = filePanelClosed
	if entry.stopWatch != nil {
		entry.stopWatch()
		entry.stopWatch = nil
	}
	entry.cancelPanel()
	a.removeFilePanel(entry)

	// 3. Silence ONLY on whole-App shutdown (D4474 #2) or FFI fatal unwind.
	if !a.canAcceptWindow() || !a.admitUserCallback() || cause == cancelByAppClose {
		return
	}
	releaseAndDeliverErr := func(err error) {
		if !ffiOutboundAllowed() {
			return
		}
		closePanic := callRecover(func() {
			tr.releaseQueuedWith(closeFilesIgnoredErr)
		})
		if !a.canAcceptWindow() || !a.admitUserCallback() {
			if closePanic != nil {
				panic(closePanic)
			}
			return
		}
		deliverPanic := callRecover(func() {
			a.deliverFileDialogResult(entry, nil, err)
		})
		if finalPanic := mergePanic(closePanic, deliverPanic); finalPanic != nil {
			panic(finalPanic)
		}
	}
	if cause != cancelNone {
		releaseAndDeliverErr(ErrCanceled)
		return
	}
	if resErr != nil {
		releaseAndDeliverErr(resErr)
		return
	}
	raw, _ := tr.peekCopy(cloneFileSliceShallow)
	if _, err := validateInboundStreamHandles(raw); err != nil {
		releaseAndDeliverErr(err)
		return
	}
	if !a.canAcceptWindow() || !a.admitUserCallback() {
		entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByAppClose))
		if ffiOutboundAllowed() {
			tr.releaseQueuedWith(closeFilesIgnoredErr)
		}
		return
	}
	if (entry.callerCtx != nil && entry.callerCtx.Err() != nil) ||
		entry.cancelCause.Load() != int32(cancelNone) ||
		(entry.parentWin != nil && entry.parentWin.closed) ||
		(entry.isCx && !a.isFileDialogOwnerLive(entry)) {
		entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByCtx))
		releaseAndDeliverErr(ErrCanceled)
		return
	}
	out, _ := tr.handOff(dedupFileHandles)
	a.deliverFileDialogResult(entry, out, nil)
}

func (a *App) deliverFileDialogResult(entry *activeFilePanel, files []FileHandle, err error) {
	if entry == nil || !a.admitUserCallback() {
		return
	}
	var single FileHandle
	if len(files) > 0 {
		single = files[0]
	}
	if !entry.isCx {
		if entry.kind == fileDialogOpen && entry.appOpenDone != nil {
			entry.appOpenDone(files, err)
		} else if entry.kind == fileDialogSave && entry.appSaveDone != nil {
			entry.appSaveDone(single, err)
		}
		return
	}
	var cbCx *Cx
	if entry.ownerWin == nil {
		cbCx = newCx(a)
	} else if liveCx, ok := entry.ownerWin.buildAsyncCallbackCx(entry.ownerSlot, entry.ownerNodeID); ok {
		cbCx = liveCx
	} else {
		cbCx = &Cx{
			app:     a,
			now:     time.Now(),
			offline: &offlineNodeCtx{targetID: entry.ownerNodeID},
		}
	}
	if entry.kind == fileDialogOpen && entry.cxOpenDone != nil {
		entry.cxOpenDone(cbCx, files, err)
	} else if entry.kind == fileDialogSave && entry.cxSaveDone != nil {
		entry.cxSaveDone(cbCx, single, err)
	}
}

func (a *App) isFileDialogOwnerLive(entry *activeFilePanel) bool {
	if a == nil || !a.canAcceptWindow() || entry == nil {
		return false
	}
	if !entry.isCx || entry.ownerWin == nil {
		return true
	}
	w := entry.ownerWin
	if !w.hasLiveAsyncTree() {
		return false
	}
	if entry.ownerSlot == nil && entry.ownerNodeID == 0 {
		return true
	}
	tree := w.pipeline.tree
	ownerNodeID := entry.ownerNodeID
	if entry.ownerSlot != nil {
		if !entry.ownerSlot.mounted || !entry.ownerSlot.isAliveForTree(tree) {
			return false
		}
		ownerNodeID = entry.ownerSlot.ownerNodeID
	}
	n := tree.arena.resolve(ownerNodeID)
	if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.comp == nil {
		return false
	}
	liveSlot := n.cold.comp
	return liveSlot.mounted && !liveSlot.unmounted && !liveSlot.discarded
}

func (a *App) markFilePanelClosingOnUI(entry *activeFilePanel, cause filePanelCancelCause) {
	if a == nil || entry == nil || entry.state != filePanelOpen {
		return
	}
	entry.cancelCause.CompareAndSwap(int32(cancelNone), int32(cause))
	entry.state = filePanelClosing
}

func (w *Window) cancelFilePanelsByOwnerNode(ownerNodeID NodeID) {
	if w == nil || w.app == nil || !ownerNodeID.Valid() || len(w.app.filePanels) == 0 {
		return
	}
	for _, e := range slices.Clone(w.app.filePanels) {
		if e == nil || e.state == filePanelClosed || e.ownerWin != w {
			continue
		}
		if e.ownerNodeID == ownerNodeID || (e.ownerSlot != nil && e.ownerSlot.ownerNodeID == ownerNodeID) {
			e.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByOwnerDead))
			if e.state == filePanelOpen {
				e.state = filePanelClosing
			}
			e.cancelPanel()
		}
	}
}

func (w *Window) cancelFilePanelsOnWindowClose() {
	if w == nil || w.app == nil || len(w.app.filePanels) == 0 {
		return
	}
	for _, e := range slices.Clone(w.app.filePanels) {
		if e == nil || e.state == filePanelClosed {
			continue
		}
		isOwner := e.ownerWin == w
		isParent := e.parentWin == w
		if !isOwner && !isParent {
			continue
		}
		reason := cancelByParentClose
		if isOwner {
			reason = cancelByOwnerDead
		}
		e.cancelCause.CompareAndSwap(int32(cancelNone), int32(reason))
		if e.state == filePanelOpen {
			e.state = filePanelClosing
		}
		e.cancelPanel()
	}
}

func (w *Window) onCloseSystemIntegration() {
	if w == nil || w.app == nil {
		return
	}
	w.cancelFilePanelsOnWindowClose()
	w.input.extOutPending = externalDragOutPending{}
	w.input.retireExternalDragNoWake(deliverySilent, false)
	w.cancelExternalDragOutsOnWindowClose()
}

func (a *App) abortAllFilePanelsOnAppClose() any {
	if a == nil {
		return nil
	}
	var merged any
	panels := a.filePanels
	a.filePanels = nil
	for _, e := range panels {
		if e == nil || e.state == filePanelClosed {
			continue
		}
		e.cancelCause.CompareAndSwap(int32(cancelNone), int32(cancelByAppClose))
		e.state = filePanelClosed
		if e.stopWatch != nil {
			e.stopWatch()
			e.stopWatch = nil
		}
		merged = mergePanic(merged, callRecover(e.cancelPanel))
	}
	stub := a.fileDialogStub
	if stub == nil {
		return merged
	}
	for _, p := range stub.pending {
		if p != nil {
			p.settled = true
		}
	}
	stub.pending = nil
	openQ := stub.openQueue
	stub.openQueue = nil
	for _, item := range openQ {
		merged = mergePanic(merged, callRecover(func() {
			closeFilesIgnoredErr(item.files)
		}))
	}
	saveQ := stub.saveQueue
	stub.saveQueue = nil
	for _, item := range saveQ {
		merged = mergePanic(merged, callRecover(func() {
			closeFilesIgnoredErr(item.files)
		}))
	}
	stub.requests = nil
	a.fileDialogStub = nil
	return merged
}

// --- Headless bridge methods (FileDialogBridge & WindowCloseBridge) ---

func (hc *headlessCore) StubOpenFiles(files []any, err error) {
	handles := extractBridgeFileHandles(files)
	if hc == nil {
		closeFilesIgnoredErr(handles)
		return
	}
	admitted := false
	defer func() {
		if !admitted {
			closeFilesIgnoredErr(handles)
		}
	}()
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.StubOpenFiles")
	if hc.isClosed() || hc.app == nil || !hc.app.canAcceptWindow() {
		return
	}
	stub := hc.app.ensureFileDialogStub()
	if err != nil {
		toClose := handles
		handles = nil
		stub.openQueue = append(stub.openQueue, stubFileDialogEntry{err: err})
		admitted = true
		closeFilesIgnoredErr(toClose)
		return
	}
	stub.openQueue = append(stub.openQueue, stubFileDialogEntry{files: handles, err: err})
	admitted = true
}

func (hc *headlessCore) StubSaveFile(file any, err error) {
	var handles []FileHandle
	if h, ok := extractBridgeFileHandle(file); ok {
		handles = []FileHandle{h}
	}
	if hc == nil {
		closeFilesIgnoredErr(handles)
		return
	}
	admitted := false
	defer func() {
		if !admitted {
			closeFilesIgnoredErr(handles)
		}
	}()
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Headless.StubSaveFile")
	if hc.isClosed() || hc.app == nil || !hc.app.canAcceptWindow() {
		return
	}
	stub := hc.app.ensureFileDialogStub()
	if err != nil {
		toClose := handles
		handles = nil
		stub.saveQueue = append(stub.saveQueue, stubFileDialogEntry{err: err})
		admitted = true
		closeFilesIgnoredErr(toClose)
		return
	}
	stub.saveQueue = append(stub.saveQueue, stubFileDialogEntry{files: handles, err: err})
	admitted = true
}

func (hc *headlessCore) HoldFileDialogs(hold bool) {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.HoldFileDialogs") {
		return
	}
	hc.app.ensureFileDialogStub().hold = hold
}

func (hc *headlessCore) PendingFileDialogs() []corebridge.PendingFileDialogHandle {
	if !hc.checkHeadlessAsyncReadAllowed("Headless.PendingFileDialogs") {
		return nil
	}
	stub := hc.app.fileDialogStub
	if stub == nil || len(stub.pending) == 0 {
		return nil
	}
	out := make([]corebridge.PendingFileDialogHandle, len(stub.pending))
	for i, p := range stub.pending {
		out[i] = p
	}
	return out
}

func (hc *headlessCore) FileDialogRequests() []corebridge.FileDialogRequestDTO {
	if !hc.checkHeadlessAsyncReadAllowed("Headless.FileDialogRequests") {
		return nil
	}
	stub := hc.app.fileDialogStub
	if stub == nil || len(stub.requests) == 0 {
		return nil
	}
	out := make([]corebridge.FileDialogRequestDTO, len(stub.requests))
	for i, req := range stub.requests {
		out[i] = cloneFileDialogRequestDTO(req)
	}
	return out
}

func (hc *headlessCore) ClearFileDialogRequests() {
	if !hc.checkHeadlessAsyncWriteAllowed("Headless.ClearFileDialogRequests") {
		return
	}
	if hc.app.fileDialogStub != nil {
		hc.app.fileDialogStub.requests = nil
	}
}

func (hc *headlessCore) RequestClose() {
	if hc == nil || hc.isClosed() {
		return
	}
	checkWindowStateWriteAllowed(hc.app, hc.pipeline(), "Window.RequestClose")
	if hc.win.isBlockedByModalFilePanel() {
		return
	}
	hc.Close()
}
