package core

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	shellStatFn  = os.Stat
	shellLstatFn = os.Lstat
)

func statPathContext(reqCtx context.Context, statFn func(string) (os.FileInfo, error), path string) error {
	if reqCtx.Err() != nil {
		return ErrCanceled
	}
	ch := make(chan error, 1)
	go func() {
		// Captures ONLY statFn, path, ch — zero App/Window/op/lease refs.
		_, err := statFn(path)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-reqCtx.Done():
		return ErrCanceled
	}
}

func (a *App) recordLastInputWindow(w *Window) {
	if !a.canAcceptWindow() {
		return
	}
	if s := a.sysOps.Load(); s != nil && s.lastInputWin == w {
		return
	}
	a.ensureSysOps().lastInputWin = w
}

func (a *App) liveLastInputWindow() *Window {
	s := a.sysOps.Load()
	if s == nil || s.lastInputWin == nil || s.lastInputWin.closed {
		return nil
	}
	return s.lastInputWin
}

func (a *App) findLiveWindow(pred func(*Window) bool) *Window {
	for _, w := range a.windows {
		if w != nil && !w.closed && pred(w) {
			return w
		}
	}
	return nil
}

func (a *App) launchSourceWindowObj(from *Window) *Window {
	if from != nil && !from.closed {
		return from
	}
	if w := a.findLiveWindow(func(w *Window) bool { return !w.hidden && w.active }); w != nil {
		return w
	}
	last := a.liveLastInputWindow()
	if last != nil && !last.hidden {
		return last
	}
	if w := a.findLiveWindow(func(w *Window) bool { return !w.hidden }); w != nil {
		return w
	}
	if w := a.findLiveWindow(func(w *Window) bool { return w.active }); w != nil {
		return w
	}
	if last != nil {
		return last
	}
	return a.findLiveWindow(func(*Window) bool { return true })
}

func (a *App) launchSourceWindow(from *Window) platform.Window {
	if w := a.launchSourceWindowObj(from); w != nil {
		return w.plat
	}
	return nil
}

// OpenURL opens an absolute non-file URL with the host operating system's
// default handler (ADR-083). done runs at most once, asynchronously on the UI
// thread; when done is nil, non-cancel errors route to App.OnError.
func (a *App) OpenURL(ctx context.Context, rawURL string, done func(err error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.OpenURL")
	if !a.canAcceptWindow() {
		return
	}
	a.openURLInternal(nil, nil, 0, false, normalizeCallerCtx(ctx, context.Background()), rawURL, wrapAppErrDone(done))
}

// OpenURL opens an absolute non-file URL scoped to cx's owning component/window.
func (cx *Cx) OpenURL(ctx context.Context, rawURL string, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.OpenURL")
	if !ok {
		return
	}
	sc.app.openURLInternal(sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, rawURL, done)
}

func (a *App) openURLInternal(
	win *Window,
	slot *componentSlot,
	ownerNodeID NodeID,
	isCx bool,
	ctx context.Context,
	rawURL string,
	deliverUI func(*Cx, error),
) {
	s := a.ensureSysOps()
	fail := func(err error) {
		a.failValidationAsync(s, failValidationSpec{
			win: win, slot: slot, ownerNodeID: ownerNodeID, isCx: isCx, err: err, deliverUI: deliverUI,
		})
	}
	if ctx.Err() != nil {
		fail(ErrCanceled)
		return
	}
	if err := platform.ValidateExternalURL(rawURL); err != nil {
		fail(fmt.Errorf("%w: %w", ErrInvalidInput, err))
		return
	}
	var launcher platform.Launcher
	if a.plat != nil {
		var ok bool
		launcher, ok = a.plat.(platform.Launcher)
		if !ok {
			fail(ErrUnsupported)
			return
		}
	}
	op := newSysAsyncOp(s, sysAsyncOpSpec{
		app:              a,
		win:              win,
		slot:             slot,
		ownerNodeID:      ownerNodeID,
		isCx:             isCx,
		allowEarlyCancel: true,
		callerCtx:        ctx,
		deliverUI:        deliverUI,
	})
	if a.plat != nil {
		launcher.OpenURL(op.ctx, rawURL, a.launchSourceWindow(win), op.wrapPlatformDone(s))
		return
	}
	a.postOpCompletionWithLease(s, op, func() {
		if op.isSettled() || !a.canAcceptWindow() {
			return
		}
		if op.ctx.Err() != nil {
			op.finishOnUI(ErrCanceled)
			return
		}
		if a.plat == nil {
			op.commitOnSuccessUI = func() {
				s.ensureHeadlessAsync().recordOpenedTarget(openedTargetRecord{
					kind: "url",
					url:  rawURL,
				})
			}
			op.finishOnUI(nil)
			return
		}
		l, ok := a.plat.(platform.Launcher)
		if !ok {
			op.finishOnUI(ErrUnsupported)
			return
		}
		l.OpenURL(op.ctx, rawURL, a.launchSourceWindow(win), op.wrapPlatformDone(s))
	})
}

type shellFileOpKind uint8

const (
	shellOpOpen shellFileOpKind = iota
	shellOpReveal
	shellOpTrash
)

func shellFileOpMeta(kind shellFileOpKind) (opName, headlessKind string, allowEarlyCancel bool, statFn func(string) (os.FileInfo, error)) {
	switch kind {
	case shellOpReveal:
		return "RevealFile", "reveal", false, shellLstatFn
	case shellOpTrash:
		return "TrashFile", "trash", false, shellLstatFn
	default:
		return "OpenFile", "open", true, shellStatFn
	}
}

func resolveNativeOpenFile(plat platform.Platform) (platform.Launcher, bool) {
	l, ok := plat.(platform.Launcher)
	if !ok {
		return nil, false
	}
	if probe, ok := plat.(platform.LauncherFileSupport); ok && probe.OpenFileSupport() != platform.CapabilitySupported {
		return nil, false
	}
	return l, true
}

func resolveNativeShellFiles(plat platform.Platform) (platform.ShellFiles, bool) {
	sf, ok := plat.(platform.ShellFiles)
	if !ok {
		return nil, false
	}
	if probe, ok := plat.(platform.ShellFileSupport); ok && probe.ShellFilesSupport() != platform.CapabilitySupported {
		return nil, false
	}
	return sf, true
}

func supportsNativeShellFile(plat platform.Platform, kind shellFileOpKind) bool {
	if kind == shellOpOpen {
		_, ok := resolveNativeOpenFile(plat)
		return ok
	}
	_, ok := resolveNativeShellFiles(plat)
	return ok
}

func invokeNativeShellFile(
	plat platform.Platform,
	kind shellFileOpKind,
	ctx context.Context,
	path string,
	from platform.Window,
	done func(error),
) bool {
	if kind == shellOpOpen {
		l, ok := resolveNativeOpenFile(plat)
		if !ok {
			return false
		}
		l.OpenFile(ctx, path, from, done)
		return true
	}
	sf, ok := resolveNativeShellFiles(plat)
	if !ok {
		return false
	}
	if kind == shellOpReveal {
		sf.RevealFile(ctx, path, from, done)
	} else {
		sf.TrashFile(ctx, path, from, done)
	}
	return true
}

// OpenFile opens a local file with the host operating system's default handler.
func (a *App) OpenFile(ctx context.Context, file FileHandle, done func(err error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.OpenFile")
	if !a.canAcceptWindow() {
		return
	}
	a.dispatchShellFile(shellOpOpen, nil, nil, 0, false, normalizeCallerCtx(ctx, context.Background()), file, wrapAppErrDone(done))
}

// RevealFile reveals a local file in the host file manager.
func (a *App) RevealFile(ctx context.Context, file FileHandle, done func(err error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.RevealFile")
	if !a.canAcceptWindow() {
		return
	}
	a.dispatchShellFile(shellOpReveal, nil, nil, 0, false, normalizeCallerCtx(ctx, context.Background()), file, wrapAppErrDone(done))
}

// TrashFile moves a local file to the host trash or recycle bin.
func (a *App) TrashFile(ctx context.Context, file FileHandle, done func(err error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.TrashFile")
	if !a.canAcceptWindow() {
		return
	}
	a.dispatchShellFile(shellOpTrash, nil, nil, 0, false, normalizeCallerCtx(ctx, context.Background()), file, wrapAppErrDone(done))
}

// OpenFile opens a local file scoped to cx's owning component/window.
func (cx *Cx) OpenFile(ctx context.Context, file FileHandle, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.OpenFile")
	if !ok {
		return
	}
	sc.app.dispatchShellFile(shellOpOpen, sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, file, done)
}

// RevealFile reveals a local file scoped to cx's owning component/window.
func (cx *Cx) RevealFile(ctx context.Context, file FileHandle, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.RevealFile")
	if !ok {
		return
	}
	sc.app.dispatchShellFile(shellOpReveal, sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, file, done)
}

// TrashFile moves a local file to trash scoped to cx's owning component/window.
func (cx *Cx) TrashFile(ctx context.Context, file FileHandle, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.TrashFile")
	if !ok {
		return
	}
	sc.app.dispatchShellFile(shellOpTrash, sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, file, done)
}

func (a *App) dispatchShellFile(
	kind shellFileOpKind,
	win *Window,
	slot *componentSlot,
	ownerNodeID NodeID,
	isCx bool,
	ctx context.Context,
	file FileHandle,
	deliverUI func(*Cx, error),
) {
	s := a.ensureSysOps()
	opName, headlessKind, allowEarlyCancel, statFn := shellFileOpMeta(kind)
	fail := func(err error) {
		a.failValidationAsync(s, failValidationSpec{
			win: win, slot: slot, ownerNodeID: ownerNodeID, isCx: isCx, err: err, deliverUI: deliverUI,
		})
	}
	if ctx.Err() != nil {
		fail(ErrCanceled)
		return
	}
	if isNilFileHandle(file) {
		fail(fmt.Errorf("%w: %s requires a non-nil FileHandle", ErrInvalidInput, opName))
		return
	}
	rawPath := file.Path()
	if rawPath == "" {
		fail(ErrUnsupported)
		return
	}
	if strings.IndexByte(rawPath, 0) >= 0 {
		fail(fmt.Errorf("%w: %s path contains a NUL byte", ErrInvalidInput, opName))
		return
	}
	cleanPath := filepath.Clean(rawPath)
	if a.plat != nil && !supportsNativeShellFile(a.plat, kind) {
		fail(ErrUnsupported)
		return
	}
	op := newSysAsyncOp(s, sysAsyncOpSpec{
		app:              a,
		win:              win,
		slot:             slot,
		ownerNodeID:      ownerNodeID,
		isCx:             isCx,
		allowEarlyCancel: allowEarlyCancel,
		callerCtx:        ctx,
		deliverUI:        deliverUI,
	})
	wl := s.acquireLease(a)
	go func() {
		transferred := false
		defer func() {
			if !transferred {
				wl.release()
			}
		}()
		statErr := statPathContext(op.ctx, statFn, cleanPath)
		if op.isSettled() {
			return
		}
		transferred = true
		a.postOpCompletionWithExistingLease(wl, op, func() {
			a.commitShellFileOnUI(s, op, kind, opName, headlessKind, win, cleanPath, statErr)
		})
	}()
}

func (a *App) commitShellFileOnUI(
	s *appSystemOps,
	op *sysAsyncOp,
	kind shellFileOpKind,
	opName, headlessKind string,
	win *Window,
	cleanPath string,
	statErr error,
) {
	if op.isSettled() || !a.canAcceptWindow() {
		return
	}
	if op.ctx.Err() != nil {
		op.finishOnUI(ErrCanceled)
		return
	}
	if statErr != nil {
		op.finishOnUI(fmt.Errorf("core: %s %q: %w", opName, cleanPath, statErr))
		return
	}
	if a.plat == nil {
		op.commitOnSuccessUI = func() {
			s.ensureHeadlessAsync().recordOpenedTarget(openedTargetRecord{
				kind: headlessKind,
				path: cleanPath,
			})
		}
		op.finishOnUI(nil)
		return
	}
	if !invokeNativeShellFile(a.plat, kind, op.ctx, cleanPath, a.launchSourceWindow(win), op.wrapPlatformDone(s)) {
		op.finishOnUI(ErrUnsupported)
	}
}

// ShareSupport reports whether Window.Share can present a native share sheet
// (ADR-083).
func (a *App) ShareSupport() CapabilitySupport {
	if a == nil {
		return CapabilityUnsupported
	}
	checkPeekAllowed(a, "App.ShareSupport")
	if a.isVerifyReadOnly() || !a.canAcceptWindow() {
		return CapabilityUnsupported
	}
	if sup, handled := a.queryNativeShareSupport(a.launchSourceWindowObj(nil)); handled {
		return sup
	}
	if s := a.sysOps.Load(); s != nil && s.headlessAsync != nil {
		return s.headlessAsync.shareSupport
	}
	return CapabilitySupported
}

type windowShareState struct {
	active *shareRequest
}

type shareRequest struct {
	op *sysAsyncOp
}

func (req *shareRequest) isCanceledOrInactive(w *Window) bool {
	return w.closed || w.share == nil || w.share.active != req || req.op.ctx.Err() != nil
}

type shareFileKind uint8

const (
	shareFileLocal shareFileKind = iota
	shareFileRetained
	shareFileDeferred
)

type shareFileItem struct {
	kind     shareFileKind
	path     string
	name     string
	mimeType string
	size     int64
	handle   FileHandle
	retained *platform.ShareStreamFile
}

type shareSpec struct {
	text            string
	hasText         bool
	html            string
	urls            []string
	files           []shareFileItem
	hasStreams      bool
	frozenImg       image.Image
	remainingBudget int
}

func (sp shareSpec) clipboardData(img platform.PendingImage, localPaths []string) platform.ClipboardData {
	return platform.ClipboardData{
		Text:    sp.text,
		HasText: sp.hasText,
		HTML:    sp.html,
		Image:   img,
		URLs:    sp.urls,
		Files:   localPaths,
	}
}

func (sp shareSpec) headlessRecord(files []openedTargetFile) openedTargetRecord {
	return openedTargetRecord{
		kind:    "share",
		text:    sp.text,
		hasText: sp.hasText,
		html:    sp.html,
		image:   sp.frozenImg,
		urls:    sp.urls,
		files:   files,
	}
}

func isFiniteRect(r Rect) bool {
	return !math.IsNaN(float64(r.X)) && !math.IsInf(float64(r.X), 0) &&
		!math.IsNaN(float64(r.Y)) && !math.IsInf(float64(r.Y), 0) &&
		!math.IsNaN(float64(r.Width)) && !math.IsInf(float64(r.Width), 0) &&
		!math.IsNaN(float64(r.Height)) && !math.IsInf(float64(r.Height), 0)
}

func focusedNodeShareAnchor(w *Window) (Rect, bool) {
	if w.pipeline == nil || w.pipeline.tree == nil || w.focus.nodeID == 0 {
		return Rect{}, false
	}
	fn := w.pipeline.tree.arena.resolve(w.focus.nodeID)
	if fn == nil {
		return Rect{}, false
	}
	wb, ok := nodeWindowBounds(w.pipeline.tree, fn)
	if !ok || wb.Empty() || !isFiniteRect(wb) {
		return Rect{}, false
	}
	return wb, true
}

func normalizeShareAnchor(w *Window, anchor Rect) platform.Rect {
	var viewW, viewH float32
	if w.pipeline != nil {
		viewW, viewH = w.pipeline.viewWidth, w.pipeline.viewHeight
	}
	r := anchor
	if r.Empty() || !isFiniteRect(r) {
		if wb, ok := focusedNodeShareAnchor(w); ok {
			r = wb
		} else {
			r = Rect{X: viewW / 2, Y: viewH / 2, Width: 1, Height: 1}
		}
	}
	if viewW > 0 && viewH > 0 {
		r.X = min(max(r.X, 0), max(viewW-1, 0))
		r.Y = min(max(r.Y, 0), max(viewH-1, 0))
		r.Width = max(min(r.Width, viewW-r.X), 1)
		r.Height = max(min(r.Height, viewH-r.Y), 1)
	}
	return platform.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}

func consumeShareBudget(remaining *int, n int) error {
	if n > *remaining {
		return ErrDataTooLarge
	}
	*remaining -= n
	return nil
}

func parseShareURLs(rawURLs []string) ([]string, error) {
	var clean []string
	for _, raw := range rawURLs {
		if strings.IndexByte(raw, 0) >= 0 {
			return nil, fmt.Errorf("%w: Share URL contains a NUL byte", ErrInvalidInput)
		}
		if u := strings.TrimSpace(raw); u != "" {
			clean = append(clean, u)
		}
	}
	return clean, nil
}

func parseShareFiles(rawFiles []FileHandle) (files []shareFileItem, localPaths []string, hasStreams bool, err error) {
	for _, f := range rawFiles {
		if isNilFileHandle(f) {
			continue
		}
		rawPath := f.Path()
		if rawPath == "" {
			files = append(files, shareFileItem{
				kind:     shareFileDeferred,
				name:     f.Name(),
				mimeType: f.MIMEType(),
				size:     f.Size(),
				handle:   f,
			})
			hasStreams = true
			continue
		}
		if strings.IndexByte(rawPath, 0) >= 0 {
			return nil, nil, false, fmt.Errorf("%w: Share file path contains a NUL byte", ErrInvalidInput)
		}
		clean := filepath.Clean(rawPath)
		files = append(files, shareFileItem{kind: shareFileLocal, path: clean})
		localPaths = append(localPaths, clean)
	}
	return files, localPaths, hasStreams, nil
}

func consumeShareTextAndListBudget(remaining *int, text, html string, urls, localPaths []string) error {
	if err := consumeShareBudget(remaining, len(text)); err != nil {
		return err
	}
	if err := consumeShareBudget(remaining, len(html)); err != nil {
		return err
	}
	for _, u := range urls {
		if err := consumeShareBudget(remaining, len(u)); err != nil {
			return err
		}
	}
	for _, p := range localPaths {
		if err := consumeShareBudget(remaining, len(p)); err != nil {
			return err
		}
	}
	return nil
}

// prepareShareSpec enforces Step 1 canonical validation order:
// validate text/HTML/URLs/local paths, ValidateClipboardData(cd), and cross-field
// byte budget (<= 16 MiB) BEFORE calling validateAndClonePackageImage(pkg.Image).
func prepareShareSpec(pkg DataPackage) (shareSpec, error) {
	if strings.IndexByte(pkg.Text, 0) >= 0 || strings.IndexByte(pkg.HTML, 0) >= 0 {
		return shareSpec{}, fmt.Errorf("%w: Share text contains a NUL byte", ErrInvalidInput)
	}
	hasText := pkg.hasText || pkg.Text != ""
	cleanURLs, err := parseShareURLs(pkg.URLs)
	if err != nil {
		return shareSpec{}, err
	}
	files, localPaths, hasStreams, err := parseShareFiles(pkg.Files)
	if err != nil {
		return shareSpec{}, err
	}
	if !hasText && pkg.HTML == "" && len(cleanURLs) == 0 && len(files) == 0 && pkg.Image == nil {
		return shareSpec{}, fmt.Errorf("%w: Share package has no shareable content", ErrInvalidInput)
	}
	cd := platform.ClipboardData{
		Text:    pkg.Text,
		HasText: hasText,
		HTML:    pkg.HTML,
		URLs:    cleanURLs,
		Files:   localPaths,
	}
	if err := platform.ValidateClipboardData(cd); err != nil {
		return shareSpec{}, err
	}
	remaining := platform.MaxDataPackageBytes
	if err := consumeShareTextAndListBudget(&remaining, pkg.Text, pkg.HTML, cleanURLs, localPaths); err != nil {
		return shareSpec{}, err
	}
	var frozenImg image.Image
	if pkg.Image != nil {
		frozenImg, err = validateAndClonePackageImage(pkg.Image)
		if err != nil {
			return shareSpec{}, err
		}
	}
	return shareSpec{
		text:            pkg.Text,
		hasText:         hasText,
		html:            pkg.HTML,
		urls:            cleanURLs,
		files:           files,
		hasStreams:      hasStreams,
		frozenImg:       frozenImg,
		remainingBudget: remaining,
	}, nil
}

func checkHeadlessShareSupport(s *appSystemOps) error {
	if s.headlessAsync == nil {
		return nil
	}
	switch s.headlessAsync.shareSupport {
	case CapabilityUnsupported:
		return ErrUnsupported
	case CapabilityRequiresPackage:
		return ErrUnavailable
	default:
		return nil
	}
}

func resolveNativeShareTarget(a *App, w *Window, hasStreams bool) (platform.ShareTarget, error) {
	target, _, _, aborted, err := a.probeNativeShareTarget(w, hasStreams)
	if aborted {
		return nil, ErrUnavailable
	}
	return target, err
}

func retainShareStreams(a *App, files []shareFileItem) (aborted bool, err error) {
	for i := range files {
		if files[i].kind != shareFileDeferred {
			continue
		}
		retainer, ok := files[i].handle.(platform.ShareStreamRetainer)
		if !ok {
			continue
		}
		sf, ab, err := a.retainNativeShareStream(retainer)
		if ab {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if sf.OpenRead == nil {
			return false, fmt.Errorf("%w: ShareStreamRetainer returned nil OpenRead", ErrInvalidInput)
		}
		if sf.Name == "" {
			sf.Name = files[i].name
		}
		if sf.MIMEType == "" {
			sf.MIMEType = files[i].mimeType
		}
		if sf.Size == 0 && files[i].size > 0 {
			sf.Size = files[i].size
		}
		files[i].kind = shareFileRetained
		files[i].retained = &sf
		files[i].handle = nil
	}
	return false, nil
}

func (a *App) cancelActiveShare(w *Window, old *shareRequest) {
	if old == nil {
		return
	}
	w.share.active = nil
	old.op.requestCancelOnUI(sysCancelReasonSuperseded)
}

func safeCloseReader(rc io.ReadCloser) {
	if rc != nil {
		_ = callRecover(func() {
			_ = rc.Close()
		})
	}
}

func abandonReader(rc io.ReadCloser) {
	if rc != nil {
		go safeCloseReader(rc)
	}
}

func openShareStreamContext(reqCtx context.Context, openFn func() (io.ReadCloser, error)) (io.ReadCloser, error) {
	if reqCtx.Err() != nil {
		return nil, ErrCanceled
	}
	var (
		mu        sync.Mutex
		abandoned bool
		done      = make(chan struct{})
		resRC     io.ReadCloser
		resErr    error
	)
	go func() {
		// Captures ONLY openFn and local sync/result vars — zero App/Window/op/lease refs.
		var rc io.ReadCloser
		var err error
		if p := callRecover(func() { rc, err = openFn() }); p != nil {
			err = fmt.Errorf("core: share FileHandle.OpenRead panic: %v", p)
		}
		var closeRC io.ReadCloser
		mu.Lock()
		switch {
		case abandoned:
			closeRC = rc
		case err != nil:
			// Publish (nil, err) first so worker never waits on foreign Close().
			closeRC = rc
			resErr = err
			close(done)
		default:
			resRC = rc
			close(done)
		}
		mu.Unlock()
		safeCloseReader(closeRC)
	}()
	select {
	case <-done:
		return resRC, resErr
	case <-reqCtx.Done():
		mu.Lock()
		abandoned = true
		lateRC := resRC
		resRC = nil
		mu.Unlock()
		abandonReader(lateRC)
		return nil, ErrCanceled
	}
}

type readStreamResult struct {
	data []byte
	err  error
}

// readOpenedShareStreamContext takes exclusive ownership of non-nil rc.
// Post-open cancellation is checked BEFORE launching the read helper so a
// canceled request never initiates ReadLimited and closes rc asynchronously
// via abandonReader. Otherwise the zero-capture read helper publishes the
// buffered result to resCh (cap 1, single sender, non-blocking) BEFORE
// calling safeCloseReader(rc) serially after ReadLimited returns, so a
// blocking or panicking foreign Close() never stalls settlement or leases
// while strictly preserving zero concurrent Read/Close and closeCalls == 1.
func readOpenedShareStreamContext(reqCtx context.Context, rc io.ReadCloser, remainingBudget *int) ([]byte, error) {
	if reqCtx.Err() != nil {
		abandonReader(rc)
		return nil, ErrCanceled
	}
	limit := *remainingBudget
	resCh := make(chan readStreamResult, 1)
	go func() {
		// Captures ONLY rc, limit, resCh — zero App/Window/op/lease refs.
		var data []byte
		var readErr error
		defer func() {
			resCh <- readStreamResult{data: data, err: readErr}
			safeCloseReader(rc)
		}()
		if p := callRecover(func() {
			data, readErr = platform.ReadLimited(rc, limit)
		}); p != nil {
			readErr = fmt.Errorf("core: share FileHandle.Read panic: %v", p)
		}
	}()
	select {
	case res := <-resCh:
		if reqCtx.Err() != nil {
			return nil, ErrCanceled
		}
		if res.err != nil {
			return nil, res.err
		}
		*remainingBudget -= len(res.data)
		return res.data, nil
	case <-reqCtx.Done():
		return nil, ErrCanceled
	}
}

func readShareStreamContext(reqCtx context.Context, openFn func() (io.ReadCloser, error), remainingBudget *int) ([]byte, error) {
	rc, err := openShareStreamContext(reqCtx, openFn)
	if err != nil {
		return nil, err
	}
	if rc == nil {
		return nil, fmt.Errorf("%w: share FileHandle.OpenRead returned nil reader", ErrInvalidInput)
	}
	return readOpenedShareStreamContext(reqCtx, rc, remainingBudget)
}

func bufferedShareStreamFile(name, mimeType string, data []byte) platform.ShareStreamFile {
	return platform.ShareStreamFile{
		Name:     name,
		MIMEType: mimeType,
		Size:     int64(len(data)),
		OpenRead: func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		},
	}
}

func hasLocalOrDeferredFile(files []shareFileItem) bool {
	for i := range files {
		if files[i].kind != shareFileRetained {
			return true
		}
	}
	return false
}

type sharePreparedPayload struct {
	localPaths    []string
	streamFiles   []platform.ShareStreamFile
	headlessFiles []openedTargetFile
	png           []byte
}

func prepareSharePayloadOffUI(reqCtx context.Context, spec shareSpec) (prep sharePreparedPayload, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("core: Share preparation panic: %v", r)
		}
	}()
	remaining := spec.remainingBudget
	for i := range spec.files {
		item := spec.files[i]
		if item.kind == shareFileLocal {
			if statErr := statPathContext(reqCtx, shellStatFn, item.path); statErr != nil {
				return sharePreparedPayload{}, fmt.Errorf("core: Share %q: %w", item.path, statErr)
			}
			prep.localPaths = append(prep.localPaths, item.path)
			prep.headlessFiles = append(prep.headlessFiles, openedTargetFile{path: item.path})
			continue
		}
		var openFn func() (io.ReadCloser, error)
		name, mimeType := item.name, item.mimeType
		if item.kind == shareFileRetained {
			openFn = item.retained.OpenRead
			name, mimeType = item.retained.Name, item.retained.MIMEType
		} else {
			openFn = item.handle.OpenRead
		}
		data, readErr := readShareStreamContext(reqCtx, openFn, &remaining)
		if readErr != nil {
			return sharePreparedPayload{}, readErr
		}
		prep.streamFiles = append(prep.streamFiles, bufferedShareStreamFile(name, mimeType, data))
		prep.headlessFiles = append(prep.headlessFiles, openedTargetFile{
			name:     name,
			mimeType: mimeType,
			data:     data,
		})
	}
	if spec.frozenImg != nil {
		pngBytes, encErr := encodeFrozenPNGContext(reqCtx, spec.frozenImg, platform.MaxClipboardImageBytes)
		if encErr != nil {
			return sharePreparedPayload{}, encErr
		}
		prep.png = pngBytes
	}
	return prep, nil
}

func (a *App) dispatchNativeShareOnUI(
	s *appSystemOps,
	w *Window,
	op *sysAsyncOp,
	spec shareSpec,
	pendingImg platform.PendingImage,
	localPaths []string,
	streamFiles []platform.ShareStreamFile,
	normAnchor platform.Rect,
) bool {
	data := platform.ShareData{
		Clipboard:   spec.clipboardData(pendingImg, localPaths),
		StreamFiles: streamFiles,
	}
	native, aborted, err := a.invokeNativeShare(w, op.ctx, len(streamFiles) > 0, data, normAnchor, op.wrapPlatformDone(s))
	if aborted {
		op.abortLifecycle()
		return true
	}
	if !native {
		return false
	}
	if err != nil {
		op.finishOnUI(err)
	}
	return true
}

func (a *App) commitShareFastHeadlessOnUI(
	s *appSystemOps,
	w *Window,
	req *shareRequest,
	spec shareSpec,
	normAnchor platform.Rect,
) {
	op := req.op
	if op.isSettled() || !a.canAcceptWindow() {
		return
	}
	if req.isCanceledOrInactive(w) {
		op.finishOnUI(ErrCanceled)
		return
	}
	if a.dispatchNativeShareOnUI(s, w, op, spec, nil, nil, nil, normAnchor) {
		return
	}
	if err := checkHeadlessShareSupport(s); err != nil {
		op.finishOnUI(err)
		return
	}
	op.commitOnSuccessUI = func() {
		s.ensureHeadlessAsync().recordOpenedTarget(spec.headlessRecord(nil))
	}
	op.finishOnUI(nil)
}

func (a *App) commitSharePreparedOnUI(
	s *appSystemOps,
	w *Window,
	req *shareRequest,
	spec shareSpec,
	prep sharePreparedPayload,
	prepErr error,
	normAnchor platform.Rect,
) {
	op := req.op
	if op.isSettled() || !a.canAcceptWindow() {
		return
	}
	if req.isCanceledOrInactive(w) {
		op.finishOnUI(ErrCanceled)
		return
	}
	if prepErr != nil {
		op.finishOnUI(prepErr)
		return
	}
	var pendingImg platform.PendingImage
	if spec.frozenImg != nil {
		pendingImg = &readyPendingImage{png: prep.png, img: spec.frozenImg}
	}
	if a.dispatchNativeShareOnUI(s, w, op, spec, pendingImg, prep.localPaths, prep.streamFiles, normAnchor) {
		return
	}
	if err := checkHeadlessShareSupport(s); err != nil {
		op.finishOnUI(err)
		return
	}
	op.commitOnSuccessUI = func() {
		s.ensureHeadlessAsync().recordOpenedTarget(spec.headlessRecord(prep.headlessFiles))
	}
	op.finishOnUI(nil)
}

func (a *App) dispatchShareFastPath(
	s *appSystemOps,
	w *Window,
	req *shareRequest,
	spec shareSpec,
	nativeTarget platform.ShareTarget,
	normAnchor platform.Rect,
) {
	op := req.op
	if nativeTarget == nil {
		a.postOpCompletionWithLease(s, op, func() {
			a.commitShareFastHeadlessOnUI(s, w, req, spec, normAnchor)
		})
		return
	}
	var streamFiles []platform.ShareStreamFile
	if len(spec.files) > 0 {
		streamFiles = make([]platform.ShareStreamFile, len(spec.files))
		for i := range spec.files {
			streamFiles[i] = *spec.files[i].retained
		}
	}
	data := platform.ShareData{
		Clipboard:   spec.clipboardData(nil, nil),
		StreamFiles: streamFiles,
	}
	if a.invokeNativeShareWithTarget(w, nativeTarget, op.ctx, data, normAnchor, op.wrapPlatformDone(s)) {
		op.abortLifecycle()
	}
}

func (a *App) shareFromWindow(
	w *Window,
	slot *componentSlot,
	ownerNodeID NodeID,
	isCx bool,
	ctx context.Context,
	pkg DataPackage,
	anchor Rect,
	deliverUI func(*Cx, error),
) {
	if !a.canAdmitHostOutbound() {
		return
	}
	s := a.ensureSysOps()
	fail := func(err error) {
		a.failValidationAsync(s, failValidationSpec{
			win: w, slot: slot, ownerNodeID: ownerNodeID, isCx: isCx, err: err, deliverUI: deliverUI,
		})
	}
	if ctx.Err() != nil {
		fail(ErrCanceled)
		return
	}
	spec, err := prepareShareSpec(pkg)
	if err != nil {
		fail(err)
		return
	}
	nativeTarget, _, native, aborted, err := a.probeNativeShareTarget(w, spec.hasStreams)
	if aborted {
		return
	}
	if !native {
		if err := checkHeadlessShareSupport(s); err != nil {
			fail(err)
			return
		}
	} else if err != nil {
		fail(err)
		return
	}
	aborted, err = retainShareStreams(a, spec.files)
	if aborted {
		return
	}
	if err != nil {
		fail(err)
		return
	}

	normAnchor := normalizeShareAnchor(w, anchor)
	if w.share == nil {
		w.share = &windowShareState{}
	}
	req := &shareRequest{}
	op := newSysAsyncOp(s, sysAsyncOpSpec{
		app:              a,
		win:              w,
		slot:             slot,
		ownerNodeID:      ownerNodeID,
		isCx:             isCx,
		allowEarlyCancel: true,
		callerCtx:        ctx,
		onSettledUI: func() {
			if w.share != nil && w.share.active == req {
				w.share.active = nil
			}
		},
		deliverUI: deliverUI,
	})
	req.op = op
	a.cancelActiveShare(w, w.share.active)
	w.share.active = req

	needBG := hasLocalOrDeferredFile(spec.files) || (!native && spec.hasStreams) || spec.frozenImg != nil
	if !needBG {
		a.dispatchShareFastPath(s, w, req, spec, nativeTarget, normAnchor)
		return
	}

	wl := s.acquireLease(a)
	go func() {
		transferred := false
		defer func() {
			if !transferred {
				wl.release()
			}
		}()
		prep, prepErr := prepareSharePayloadOffUI(op.ctx, spec)
		if op.isSettled() {
			return
		}
		transferred = true
		a.postOpCompletionWithExistingLease(wl, op, func() {
			a.commitSharePreparedOnUI(s, w, req, spec, prep, prepErr, normAnchor)
		})
	}()
}

// Share opens the host share sheet for pkg, anchored at anchor in window
// logical coordinates (top-left origin) (ADR-083). done runs at most once,
// asynchronously on the UI thread; when done is nil, non-cancel errors route
// to App.OnError.
func (w *Window) Share(ctx context.Context, pkg DataPackage, anchor Rect, done func(err error)) {
	if w == nil || w.app == nil {
		return
	}
	checkWindowRunAllowed(w.app, w.pipeline, "Window.Share")
	if !w.app.canAcceptWindow() {
		return
	}
	ctx = normalizeCallerCtx(ctx, w.Context())
	if w.closed || w.async.closedAtomic.Load() || ctx.Err() != nil {
		s := w.app.ensureSysOps()
		w.app.failValidationAsync(s, failValidationSpec{
			err:       ErrCanceled,
			deliverUI: wrapAppErrDone(done),
		})
		return
	}
	w.app.shareFromWindow(w, nil, 0, false, ctx, pkg, anchor, wrapAppErrDone(done))
}

// Share opens the host share sheet scoped to cx's owning component/window.
func (cx *Cx) Share(ctx context.Context, pkg DataPackage, anchor Rect, done func(cx *Cx, err error)) {
	sc, ok := resolveLiveAsyncCx(cx, ctx, "Cx.Share")
	if !ok {
		return
	}
	sc.app.shareFromWindow(sc.win, sc.slot, sc.ownerNodeID, true, sc.ctx, pkg, anchor, done)
}
