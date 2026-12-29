//go:build darwin && !ios && arm64

package darwin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	nsDragOperationNone    uint64 = 0
	nsDragOperationCopy    uint64 = 1
	nsDragOperationLink    uint64 = 2
	nsDragOperationGeneric uint64 = 4
	nsDragOperationMove    uint64 = 16
)

// OpenURL implements platform.Launcher by launching url via NSWorkspace.
func (a *app) OpenURL(ctx context.Context, rawURL string, _ platform.Window, done func(error)) {
	assertMain("OpenURL")
	h, ok := a.outbound.Begin(ctx, a.Post, done)
	if !ok {
		return
	}
	if err := validateOpenURLInput(ctx, rawURL); err != nil {
		h.Settle(err, a.Post)
		return
	}
	var nsurlErr error
	withPool(func() {
		nsurl := send(class("NSURL"), "URLWithString:", nsString(rawURL))
		if nsurl == 0 {
			nsurlErr = errors.New("darwin: invalid URL")
			return
		}
		if err := a.outbound.Canceled(ctx); err != nil {
			nsurlErr = err
			return
		}
		a.launchNSURL(nsurl, h)
	})
	if nsurlErr != nil {
		h.Settle(nsurlErr, a.Post)
	}
}

// OpenFile implements platform.Launcher by opening path via NSWorkspace.
func (a *app) OpenFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	assertMain("OpenFile")
	h, ok := a.outbound.Begin(ctx, a.Post, done)
	if !ok {
		return
	}
	if err := validateOpenFileInput(ctx, path); err != nil {
		h.Settle(err, a.Post)
		return
	}
	var nsurlErr error
	withPool(func() {
		nsurl := send(class("NSURL"), "fileURLWithPath:", nsString(path))
		if nsurl == 0 {
			nsurlErr = errors.New("darwin: invalid file path")
			return
		}
		if err := a.outbound.Canceled(ctx); err != nil {
			nsurlErr = err
			return
		}
		a.launchNSURL(nsurl, h)
	})
	if nsurlErr != nil {
		h.Settle(nsurlErr, a.Post)
	}
}

func validateOpenURLInput(ctx context.Context, rawURL string) error {
	if ctx != nil && ctx.Err() != nil {
		return platform.ErrCanceled
	}
	if strings.TrimSpace(rawURL) == "" || strings.ContainsRune(rawURL, '\x00') {
		return errors.New("darwin: invalid URL")
	}
	return nil
}

func validateOpenFileInput(ctx context.Context, path string) error {
	if ctx != nil && ctx.Err() != nil {
		return platform.ErrCanceled
	}
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, '\x00') {
		return errors.New("darwin: invalid file path")
	}
	return nil
}

// launchNSURL opens nsurl with NSWorkspace. Callers have checked ctx in the
// same main-thread turn, right before this host call; the completion handler
// reports the real result through h.
func (a *app) launchNSURL(nsurl objc.ID, h *platform.OutboundHandle) {
	report := func(err error) { h.Settle(err, a.Post) }
	if a.openWorkspace != nil {
		a.openWorkspace(nsurl, report)
		return
	}
	ws := send(class("NSWorkspace"), "sharedWorkspace")
	if ws == 0 {
		report(errors.New("darwin: NSWorkspace unavailable"))
		return
	}
	cfgClass := class("NSWorkspaceOpenConfiguration")
	if cfgClass == 0 || !sendBool(ws, "respondsToSelector:", sel("openURL:configuration:completionHandler:")) {
		if !sendBool(ws, "openURL:", nsurl) {
			report(errors.New("darwin: failed to open URL"))
			return
		}
		report(nil)
		return
	}
	cfg := openWorkspaceConfiguration(cfgClass, a.suppressWorkspacePrompts)
	block := newGuardedBlock(func(_ objc.Block, _ objc.ID, nsErr objc.ID) {
		var err error
		if nsErr != 0 {
			withPool(func() {
				desc := goString(send(nsErr, "localizedDescription"))
				if desc == "" {
					desc = "failed to open target"
				}
				err = fmt.Errorf("darwin: %s", desc)
			})
		}
		report(err)
	})
	send(ws, "openURL:configuration:completionHandler:", nsurl, cfg, block)
	block.Release()
}

func openWorkspaceConfiguration(cfgClass objc.ID, suppressPrompts bool) objc.ID {
	cfg := send(cfgClass, "configuration")
	if suppressPrompts && cfg != 0 {
		if sendBool(cfg, "respondsToSelector:", sel("setPromptsUserIfNeeded:")) {
			send(cfg, "setPromptsUserIfNeeded:", false)
		}
		if sendBool(cfg, "respondsToSelector:", sel("setActivates:")) {
			send(cfg, "setActivates:", false)
		}
	}
	return cfg
}

func darwinDragOperationsToPlatform(mask uint64) platform.DragOperation {
	var allowed platform.DragOperation
	if mask&nsDragOperationCopy != 0 {
		allowed |= platform.DragCopy
	}
	if mask&nsDragOperationMove != 0 {
		allowed |= platform.DragMove
	}
	if mask&nsDragOperationLink != 0 {
		allowed |= platform.DragLink
	}
	if mask&nsDragOperationGeneric != 0 {
		allowed |= platform.DragCopy | platform.DragMove | platform.DragLink
	}
	return allowed
}

func resolveDarwinDragOp(exact, rawMask uint64) uint64 {
	if rawMask&exact != 0 {
		return exact
	}
	if rawMask&nsDragOperationGeneric != 0 {
		return nsDragOperationGeneric
	}
	return nsDragOperationNone
}

func platformDragOperationToDarwin(op, allowed platform.DragOperation, rawMask uint64) uint64 {
	if allowed == 0 {
		return nsDragOperationNone
	}
	op &= allowed
	switch {
	case op&platform.DragCopy != 0:
		return resolveDarwinDragOp(nsDragOperationCopy, rawMask)
	case op&platform.DragLink != 0:
		return resolveDarwinDragOp(nsDragOperationLink, rawMask)
	case op&platform.DragMove != 0:
		return resolveDarwinDragOp(nsDragOperationMove, rawMask)
	default:
		return nsDragOperationNone
	}
}

func platformFileDragOperationToDarwin(op, allowed platform.DragOperation, rawMask uint64) uint64 {
	if allowed == 0 || allowed&platform.DragCopy == 0 {
		return nsDragOperationNone
	}
	if op&platform.DragCopy != 0 {
		return resolveDarwinDragOp(nsDragOperationCopy, rawMask)
	}
	return nsDragOperationNone
}

func draggingPasteboardFormats(pb objc.ID) platform.ClipboardFormat {
	if pb == 0 {
		return 0
	}
	return pasteboardFormatsFromTypes(send(pb, "types"))
}

func draggingViewLocation(w *window, sender objc.ID) (float32, float32) {
	loc := msgPoint(sender, sel("draggingLocation"))
	vp := msgConvPoint(w.view, sel("convertPoint:fromView:"), loc, objc.ID(0))
	return float32(vp.X), float32(vp.Y)
}

func (w *window) registerExternalDragTypes() {
	if w.view == 0 {
		return
	}
	withPool(func() {
		types := send(class("NSMutableArray"), "array")
		for _, typ := range []objc.ID{
			nsPasteboardTypeFileURL,
			nsPasteboardTypeURL,
			nsPasteboardTypeString,
			nsPasteboardTypeHTML,
			nsPasteboardTypePNG,
			nsPasteboardTypeTIFF,
		} {
			if typ != 0 {
				send(types, "addObject:", typ)
			}
		}
		// AppKit super-UTIs match conforming custom UTIs (for example JSON/XML),
		// whereas non-conforming custom UTIs declared by external apps require
		// explicit type registration to accept drops.
		for _, superUTI := range []string{"public.data", "public.item", "public.content"} {
			send(types, "addObject:", nsString(superUTI))
		}
		if int(send(types, "count")) > 0 {
			send(w.view, "registerForDraggedTypes:", types)
		}
	})
}

func (w *window) draggingMove(sender objc.ID) uint64 {
	if !w.live() || sender == 0 {
		return nsDragOperationNone
	}
	eh, ok := w.h.(platform.ExternalDragHandler)
	if !ok {
		return nsDragOperationNone
	}
	var opMask uint64
	withPool(func() {
		pb := send(sender, "draggingPasteboard")
		formats := draggingPasteboardFormats(pb)
		rawMask := uint64(send(sender, "draggingSourceOperationMask"))
		allowed := darwinDragOperationsToPlatform(rawMask)
		x, y := draggingViewLocation(w, sender)
		w.extDragActive = true
		op := eh.ExternalDrag(w, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          x,
			Y:          y,
			Formats:    formats,
			Allowed:    allowed,
			AllowedSet: true,
		})
		if formats&platform.ClipboardFiles != 0 && formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardURLs|platform.ClipboardCustom) == 0 {
			opMask = platformFileDragOperationToDarwin(op, allowed, rawMask)
		} else {
			opMask = platformDragOperationToDarwin(op, allowed, rawMask)
		}
	})
	return opMask
}

func (w *window) draggingExited() {
	w.emitDraggingExited(false)
}

func (w *window) draggingExitedForClose() {
	w.emitDraggingExited(true)
}

func (w *window) emitDraggingExited(closing bool) {
	if !closing && !w.live() {
		return
	}
	if closing && !w.extDragActive {
		return
	}
	if !w.extDragActive {
		return
	}
	w.extDragActive = false
	if eh, ok := w.h.(platform.ExternalDragHandler); ok {
		eh.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
	}
}

func (w *window) prepareForDragOperation(sender objc.ID) bool {
	if !w.live() {
		return false
	}
	if sender == 0 {
		w.extDragActive = false
		return false
	}
	_, ok := w.h.(platform.ExternalDragHandler)
	return ok
}

func (w *window) performDragOperation(sender objc.ID) bool {
	if !w.live() {
		return false
	}
	w.extDragActive = false
	if sender == 0 {
		return false
	}
	eh, ok := w.h.(platform.ExternalDragHandler)
	if !ok {
		return false
	}
	var accepted bool
	withPool(func() {
		pb := send(sender, "draggingPasteboard")
		formats := draggingPasteboardFormats(pb)
		rawMask := uint64(send(sender, "draggingSourceOperationMask"))
		allowed := darwinDragOperationsToPlatform(rawMask)
		x, y := draggingViewLocation(w, sender)
		data, err := readPasteboardDataWithOptions(pb, formats, true)
		if err != nil {
			eh.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			return
		}
		op := eh.ExternalDrag(w, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragDrop,
			X:          x,
			Y:          y,
			Formats:    formats,
			Allowed:    allowed,
			AllowedSet: true,
			Data:       data,
		})
		hasNonFile := data.HasText || data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.URLs) > 0 || len(data.Custom) > 0 || len(data.Files) == 0
		if !hasNonFile && len(data.Files) > 0 {
			accepted = platformFileDragOperationToDarwin(op, allowed, rawMask) != nsDragOperationNone
		} else {
			accepted = platformDragOperationToDarwin(op, allowed, rawMask) != nsDragOperationNone
		}
	})
	return accepted
}

const (
	nsCocoaErrorDomain   = "NSCocoaErrorDomain"
	nsUserCancelledError = 3072
	nsRectEdgeMaxY       = 3
)

// RevealFile implements platform.ShellFiles with NSWorkspace
// activateFileViewerSelectingURLs:.
func (a *app) RevealFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	assertMain("RevealFile")
	h, ok := a.outbound.Begin(ctx, a.Post, done)
	if !ok {
		return
	}
	err := a.checkShellPath(ctx, "RevealFile", path)
	if err == nil {
		withPool(func() {
			urls := fileURLArray(path)
			if cerr := a.outbound.Canceled(ctx); cerr != nil {
				err = cerr
				return
			}
			if a.revealWorkspace != nil {
				a.revealWorkspace(urls)
				return
			}
			send(send(class("NSWorkspace"), "sharedWorkspace"), "activateFileViewerSelectingURLs:", urls)
		})
	}
	h.Settle(err, a.Post)
}

// TrashFile implements platform.ShellFiles with NSWorkspace
// recycleURLs:completionHandler:, which moves the file like Finder does.
func (a *app) TrashFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	assertMain("TrashFile")
	h, ok := a.outbound.Begin(ctx, a.Post, done)
	if !ok {
		return
	}
	if err := a.checkShellPath(ctx, "TrashFile", path); err != nil {
		h.Settle(err, a.Post)
		return
	}
	report := func(err error) { h.Settle(err, a.Post) }
	var cancelErr error
	withPool(func() {
		urls := fileURLArray(path)
		if cerr := a.outbound.Canceled(ctx); cerr != nil {
			cancelErr = cerr
			return
		}
		if a.trashWorkspace != nil {
			a.trashWorkspace(urls, report)
			return
		}
		block := newGuardedBlock(func(_ objc.Block, _ objc.ID, nsErr objc.ID) {
			report(nsErrorToError(nsErr, "failed to move file to Trash"))
		})
		send(send(class("NSWorkspace"), "sharedWorkspace"), "recycleURLs:completionHandler:", urls, block)
		block.Release()
	})
	if cancelErr != nil {
		h.Settle(cancelErr, a.Post)
	}
}

// checkShellPath validates path and checks ctx and the outbound barrier right
// before a host call made in the same main-thread turn.
func (a *app) checkShellPath(ctx context.Context, op, path string) error {
	if err := validateOpenFileInput(ctx, path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err != nil {
		return fmt.Errorf("darwin: %s %q: %w", op, path, err)
	}
	if err := a.outbound.Canceled(ctx); err != nil {
		return err
	}
	return nil
}

func fileURLArray(path string) objc.ID {
	return send(class("NSArray"), "arrayWithObject:", send(class("NSURL"), "fileURLWithPath:", nsString(path)))
}

// nsErrorToError maps an NSError to ErrCanceled for user cancellation and to a
// described error otherwise; nsErr == 0 maps to nil.
func nsErrorToError(nsErr objc.ID, fallback string) error {
	if nsErr == 0 {
		return nil
	}
	var err error
	withPool(func() {
		if goString(send(nsErr, "domain")) == nsCocoaErrorDomain && int64(send(nsErr, "code")) == nsUserCancelledError {
			err = platform.ErrCanceled
			return
		}
		desc := goString(send(nsErr, "localizedDescription"))
		if desc == "" {
			desc = fallback
		}
		err = fmt.Errorf("darwin: %s", desc)
	})
	return err
}

// shareState tracks all Window.Share state on the main thread. gen grows
// monotonically across Run calls and is never reset.
type shareState struct {
	sessions          map[objc.ID]*shareSession // keyed by delegate
	pending           map[uint64]*pendingShare  // active requests awaiting presentation
	completions       []shareCompletion         // decided results awaiting non-reentrant delivery
	completionsPosted bool
	draining          bool
	latest            map[*window]uint64 // generation of each window's newest Share
	gen               uint64
}

// shareSession is one NSSharingServicePicker presentation. All fields are
// used on the main thread only.
type shareSession struct {
	win        *window
	picker     objc.ID // retained until a service is chosen or the session ends
	delegate   objc.ID // retained AmbiPlatformSharingDelegate, the key in app.share.sessions
	service    objc.ID // retained chosen service until it reports
	stopCancel func() bool
	done       func(error)
}

// ShareSupport implements platform.ShareTarget.
func (a *app) ShareSupport(platform.Window) platform.CapabilitySupport {
	if class("NSSharingServicePicker") == 0 {
		return platform.CapabilityUnsupported
	}
	return platform.CapabilitySupported
}

type shareCompletion struct {
	done func(error)
	err  error
}

// pendingShare tracks an active Share call before presentShare installs a
// shareSession. Entries are removed before stopWait or image cancellation so
// reentrant callbacks cannot settle the same request twice. Main-thread only
// except stopWait.
type pendingShare struct {
	win      *window
	img      platform.PendingImage
	done     func(error)
	stopOnce sync.Once
	cancelCh chan struct{}
}

func (p *pendingShare) stopWait() {
	if p.cancelCh == nil {
		return
	}
	p.stopOnce.Do(func() { close(p.cancelCh) })
}

func (a *app) cancelShareImageIfUnused(img platform.PendingImage) {
	if img == nil {
		return
	}
	for _, ps := range a.share.pending {
		if ps != nil && ps.img == img {
			return
		}
	}
	img.Cancel()
}

// releaseDeferred defers Objective-C releases outside active AppKit delegate
// stacks. During shutdown without an active callback frame, pendingReleases is
// drained under shutdown's autorelease pool; outside a live run loop or inside
// a callback frame during teardown, autorelease defers release to the caller's pool.
func (a *app) releaseDeferred(ids ...objc.ID) {
	if a != nil && !a.dead.Load() && (a.running || (a.shuttingDown && a.callbackDepth == 0)) {
		a.scheduleRelease(ids...)
		return
	}
	for _, id := range ids {
		if id != 0 {
			send(id, "autorelease")
		}
	}
}

func (a *app) scheduleShareCompletionsDrain() {
	if a == nil || a.shuttingDown || a.dead.Load() || a.share.draining || a.share.completionsPosted || len(a.share.completions) == 0 {
		return
	}
	a.share.completionsPosted = true
	a.Post(func() {
		a.share.completionsPosted = false
		a.drainShareCompletions()
	})
}

func (a *app) enqueueShareCompletion(done func(error), err error) {
	if done == nil {
		return
	}
	a.share.completions = append(a.share.completions, shareCompletion{done: done, err: err})
	a.scheduleShareCompletionsDrain()
}

// drainShareCompletions delivers decided Share results iteratively with a
// reentrancy guard. During normal execution it drains at most one snapshotted
// batch per turn to avoid starving the run loop; during shutdown it drains to
// completion.
func (a *app) drainShareCompletions() {
	if a == nil || a.share.draining || len(a.share.completions) == 0 {
		return
	}
	a.share.draining = true
	a.enterCallback()
	defer func() {
		a.share.draining = false
		a.leaveCallback()
		a.scheduleShareCompletionsDrain()
	}()
	budget := len(a.share.completions)
	for drained := 0; len(a.share.completions) > 0; drained++ {
		if drained >= budget && !a.shuttingDown && !a.dead.Load() {
			break
		}
		item := a.share.completions[0]
		a.share.completions[0] = shareCompletion{}
		a.share.completions = a.share.completions[1:]
		if len(a.share.completions) == 0 {
			a.share.completions = nil
		}
		item.done(item.err)
	}
}

// Share implements platform.ShareTarget with an NSSharingServicePicker
// anchored at anchor (view coordinates; the ambi view is flipped).
func (a *app) Share(ctx context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error)) {
	assertMain("Share")
	win, _ := w.(*window)
	switch {
	case a.shuttingDown || a.dead.Load():
		return
	case ctx != nil && ctx.Err() != nil:
		a.enqueueShareCompletion(done, platform.ErrCanceled)
		return
	case !shareWindowReady(win):
		a.enqueueShareCompletion(done, errors.New("darwin: Share target window is closed"))
		return
	case len(data.StreamFiles) > 0:
		a.enqueueShareCompletion(done, platform.ErrUnsupported)
		return
	}
	// Pure state commit first: register the newest Share before cancelling
	// earlier requests/sessions so reentrant teardown or img.Cancel sees gen.
	a.share.gen++
	gen := a.share.gen
	if a.share.latest == nil {
		a.share.latest = make(map[*window]uint64)
	}
	a.share.latest[win] = gen
	if a.share.pending == nil {
		a.share.pending = make(map[uint64]*pendingShare)
	}
	img := data.Clipboard.Image
	ps := &pendingShare{win: win, img: img, done: done}
	if img != nil {
		ps.cancelCh = make(chan struct{})
	}
	a.share.pending[gen] = ps

	a.cancelShareSessionsForWindowExcept(win, gen)
	if a.share.pending[gen] != ps {
		return
	}
	if a.shuttingDown || a.dead.Load() || (ctx != nil && ctx.Err() != nil) || !shareWindowReady(win) {
		a.cancelPendingShare(gen, platform.ErrCanceled)
		return
	}
	// Present one run-loop turn later: Share is usually called from a click
	// handler, and AppKit dismisses a picker shown while that mouse-up is still
	// being handled.
	present := func(png []byte) {
		a.Post(func() { a.presentShare(ctx, win, gen, data.Clipboard, png, anchor, done) })
	}
	if img == nil {
		present(nil)
		return
	}
	go func() {
		var ctxDone <-chan struct{}
		if ctx != nil {
			ctxDone = ctx.Done()
		}
		select {
		case <-img.Done():
			present(img.PNG())
		case <-ctxDone:
			// Route cancellation to the main thread so a shared PendingImage is
			// canceled only after no active Share references it.
			a.Post(func() { a.cancelPendingShare(gen, platform.ErrCanceled) })
		case <-ps.cancelCh:
		}
	}()
}

func shareWindowReady(win *window) bool {
	return win != nil && win.live() && win.view != 0 && win.nsWindow != 0
}

func (a *app) presentShare(ctx context.Context, win *window, gen uint64, d platform.ClipboardData, png []byte, anchor platform.Rect, done func(error)) {
	ps := a.share.pending[gen]
	if ps == nil {
		return
	}
	delete(a.share.pending, gen)
	isLatest := a.share.latest[win] == gen
	if isLatest {
		delete(a.share.latest, win)
	}
	ps.stopWait()
	if a.shuttingDown || a.dead.Load() {
		a.enqueueShareCompletion(done, platform.ErrCanceled)
		return
	}
	if err := platform.ShellCanceled(ctx); err != nil {
		a.enqueueShareCompletion(done, err)
		return
	}
	if !shareWindowReady(win) || !isLatest {
		a.enqueueShareCompletion(done, platform.ErrCanceled)
		return
	}
	var err error
	withPool(func() {
		items, ierr := shareItems(d, png)
		if ierr != nil {
			err = ierr
			return
		}
		picker := send(send(class("NSSharingServicePicker"), "alloc"), "initWithItems:", items)
		delegate := send(objc.ID(clsSharingDelegate), "new")
		if picker == 0 || delegate == 0 {
			if picker != 0 {
				send(picker, "release")
			}
			if delegate != 0 {
				send(delegate, "release")
			}
			err = errors.New("darwin: cannot create NSSharingServicePicker")
			return
		}
		s := &shareSession{win: win, picker: picker, delegate: delegate, done: done}
		if a.share.sessions == nil {
			a.share.sessions = make(map[objc.ID]*shareSession)
		}
		a.share.sessions[delegate] = s
		send(picker, "setDelegate:", delegate)
		if ctx != nil && ctx.Done() != nil {
			s.stopCancel = context.AfterFunc(ctx, func() {
				a.Post(func() { a.endShare(s, platform.ErrCanceled) })
			})
		}
		rect := nsRect{Origin: nsPoint{X: float64(anchor.X), Y: float64(anchor.Y)}, Size: nsSize{W: float64(anchor.W), H: float64(anchor.H)}}
		if a.showSharePicker != nil {
			a.showSharePicker(picker, rect)
			return
		}
		msgShowRelativeToRect(picker, sel("showRelativeToRect:ofView:preferredEdge:"), rect, win.view, nsRectEdgeMaxY)
	})
	if err != nil {
		a.enqueueShareCompletion(done, err)
	}
}

// shareItems converts d to picker items. HTML is shared as text only when no
// plain text (including explicit empty text via HasText) is given; Custom data
// is not shared.
func shareItems(d platform.ClipboardData, png []byte) (objc.ID, error) {
	items := send(class("NSMutableArray"), "array")
	if d.HasText || d.Text != "" {
		send(items, "addObject:", nsString(d.Text))
	} else if d.HTML != "" {
		send(items, "addObject:", nsString(d.HTML))
	}
	for _, raw := range d.URLs {
		if u := send(class("NSURL"), "URLWithString:", nsString(raw)); u != 0 {
			send(items, "addObject:", u)
		} else {
			send(items, "addObject:", nsString(raw))
		}
	}
	for _, p := range d.Files {
		send(items, "addObject:", send(class("NSURL"), "fileURLWithPath:", nsString(p)))
	}
	if len(png) > 0 {
		if img := send(send(class("NSImage"), "alloc"), "initWithData:", nsData(png)); img != 0 {
			send(items, "addObject:", send(img, "autorelease"))
		}
	}
	if send(items, "count") == 0 {
		return 0, errors.New("darwin: Share package has no shareable items")
	}
	return items, nil
}

// endShare reports err for s once and defers releasing its objects past any
// active AppKit delegate frame. A picker that is still visible is closed when
// the host supports it (macOS 13 and later).
func (a *app) endShare(s *shareSession, err error) {
	if a.share.sessions[s.delegate] != s {
		return
	}
	delete(a.share.sessions, s.delegate)
	if s.stopCancel != nil {
		s.stopCancel()
		s.stopCancel = nil
	}
	picker, service, delegate := s.picker, s.service, s.delegate
	s.picker, s.service, s.delegate = 0, 0, 0
	// Enqueue completion before closing picker so any reentrant endShare preserves FIFO order.
	a.enqueueShareCompletion(s.done, err)
	if picker != 0 || service != 0 {
		withPool(func() {
			if picker != 0 {
				send(picker, "setDelegate:", objc.ID(0))
				if err != nil && sendBool(picker, "respondsToSelector:", sel("close")) {
					send(picker, "close")
				}
			}
			if service != 0 && sendBool(service, "respondsToSelector:", sel("delegate")) && send(service, "delegate") == delegate {
				send(service, "setDelegate:", objc.ID(0))
			}
		})
	}
	a.releaseDeferred(picker, service, delegate)
}

func (a *app) detachSharePicker(s *shareSession) {
	picker := s.picker
	s.picker = 0
	if picker != 0 {
		send(picker, "setDelegate:", objc.ID(0))
		a.releaseDeferred(picker)
	}
}

// sharePickerChose handles sharingServicePicker:didChooseSharingService:. A
// nil service means the user dismissed the picker; otherwise the service
// reports completion through the same delegate.
func (a *app) sharePickerChose(delegate, service objc.ID) {
	s := a.share.sessions[delegate]
	if s == nil {
		return
	}
	if service == 0 {
		// AppKit is still inside the picker dismissal callback; detach and
		// defer release without calling close on the closing picker.
		a.detachSharePicker(s)
		a.endShare(s, platform.ErrCanceled)
		return
	}
	s.service = send(service, "retain")
	a.detachSharePicker(s)
}

func (a *app) finishShareForDelegate(delegate objc.ID, err error) {
	if s := a.share.sessions[delegate]; s != nil {
		a.endShare(s, err)
	}
}

func (a *app) shareSourceWindow(delegate objc.ID) objc.ID {
	if s := a.share.sessions[delegate]; s != nil && shareWindowReady(s.win) {
		return s.win.nsWindow
	}
	return 0
}

func (a *app) cancelPendingShare(gen uint64, err error) {
	ps := a.share.pending[gen]
	if ps == nil {
		return
	}
	// Claim, unlink, and enqueue completion before stopWait or img.Cancel so
	// synchronous reentrancy cannot settle this request twice or invert FIFO.
	delete(a.share.pending, gen)
	if a.share.latest[ps.win] == gen {
		delete(a.share.latest, ps.win)
	}
	ps.stopWait()
	a.enqueueShareCompletion(ps.done, err)
	a.cancelShareImageIfUnused(ps.img)
}

// cancelAllShareSessions cancels every active pending request and share
// session, then drains all decided completions iteratively without overwriting
// already-decided results.
func (a *app) cancelAllShareSessions() {
	if a == nil {
		return
	}
	clear(a.share.latest)
	if len(a.share.pending) > 0 {
		gens := make([]uint64, 0, len(a.share.pending))
		for gen := range a.share.pending {
			gens = append(gens, gen)
		}
		for _, gen := range gens {
			a.cancelPendingShare(gen, platform.ErrCanceled)
		}
	}
	if len(a.share.sessions) > 0 {
		ended := make([]*shareSession, 0, len(a.share.sessions))
		for _, s := range a.share.sessions {
			ended = append(ended, s)
		}
		for _, s := range ended {
			a.endShare(s, platform.ErrCanceled)
		}
	}
	a.drainShareCompletions()
}

// cancelShareSessionsForWindow ends every share session of win with
// ErrCanceled and cancels any pending share requests not shown yet (window
// teardown, or a newer Share on the same window).
func (a *app) cancelShareSessionsForWindow(win *window) {
	a.cancelShareSessionsForWindowExcept(win, 0)
}

func (a *app) cancelShareSessionsForWindowExcept(win *window, exceptGen uint64) {
	if a == nil {
		return
	}
	if exceptGen == 0 || a.share.latest[win] != exceptGen {
		delete(a.share.latest, win)
	}
	var pendingGens []uint64
	for gen, ps := range a.share.pending {
		if ps.win == win && gen != exceptGen {
			pendingGens = append(pendingGens, gen)
		}
	}
	var ended []*shareSession
	for _, s := range a.share.sessions {
		if s.win == win {
			ended = append(ended, s)
		}
	}
	for _, gen := range pendingGens {
		a.cancelPendingShare(gen, platform.ErrCanceled)
	}
	for _, s := range ended {
		a.endShare(s, platform.ErrCanceled)
	}
}

func sharingServiceError(nsErr objc.ID) error {
	if err := nsErrorToError(nsErr, "sharing service failed"); err != nil {
		return err
	}
	return errors.New("darwin: sharing service failed")
}
