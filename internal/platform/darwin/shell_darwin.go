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
	nsDragOperationNone uint64 = 0
	nsDragOperationCopy uint64 = 1
	nsDragOperationLink uint64 = 2
	nsDragOperationMove uint64 = 16
)

// OpenURL implements platform.Launcher by launching url via NSWorkspace.
func (a *app) OpenURL(ctx context.Context, rawURL string, _ platform.Window, done func(error)) {
	assertMain("OpenURL")
	if err := validateOpenURLInput(ctx, rawURL); err != nil {
		postDone(a.Post, done, err)
		return
	}
	var nsurlErr error
	withPool(func() {
		nsurl := send(class("NSURL"), "URLWithString:", nsString(rawURL))
		if nsurl == 0 {
			nsurlErr = errors.New("darwin: invalid URL")
			return
		}
		a.launchNSURL(nsurl, done)
	})
	if nsurlErr != nil {
		postDone(a.Post, done, nsurlErr)
	}
}

// OpenFile implements platform.Launcher by opening path via NSWorkspace.
func (a *app) OpenFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	assertMain("OpenFile")
	if err := validateOpenFileInput(ctx, path); err != nil {
		postDone(a.Post, done, err)
		return
	}
	var nsurlErr error
	withPool(func() {
		nsurl := send(class("NSURL"), "fileURLWithPath:", nsString(path))
		if nsurl == 0 {
			nsurlErr = errors.New("darwin: invalid file path")
			return
		}
		a.launchNSURL(nsurl, done)
	})
	if nsurlErr != nil {
		postDone(a.Post, done, nsurlErr)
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

func postDone(post func(func()), done func(error), err error) {
	if done == nil {
		return
	}
	post(func() { done(err) })
}

// launchNSURL opens nsurl with NSWorkspace. Callers have checked ctx in the
// same main-thread turn, right before this host call; the completion handler
// reports the real result.
func (a *app) launchNSURL(nsurl objc.ID, done func(error)) {
	report := func(err error) { postDone(a.Post, done, err) }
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
	block := objc.NewBlock(func(_ objc.Block, _ objc.ID, nsErr objc.ID) {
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
	return allowed
}

func platformDragOperationToDarwin(op, allowed platform.DragOperation) uint64 {
	if allowed != 0 {
		op &= allowed
	}
	switch {
	case op&platform.DragCopy != 0:
		return nsDragOperationCopy
	case op&platform.DragLink != 0:
		return nsDragOperationLink
	case op&platform.DragMove != 0:
		return nsDragOperationMove
	default:
		return nsDragOperationNone
	}
}

func platformFileDragOperationToDarwin(op, allowed platform.DragOperation) uint64 {
	if allowed != 0 && allowed&platform.DragCopy == 0 {
		return nsDragOperationNone
	}
	if op&platform.DragCopy != 0 {
		return nsDragOperationCopy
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
		allowed := darwinDragOperationsToPlatform(uint64(send(sender, "draggingSourceOperationMask")))
		x, y := draggingViewLocation(w, sender)
		w.extDragActive = true
		op := eh.ExternalDrag(w, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragMove,
			X:       x,
			Y:       y,
			Formats: formats,
			Allowed: allowed,
		})
		if formats&platform.ClipboardFiles != 0 && formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardURLs|platform.ClipboardCustom) == 0 {
			opMask = platformFileDragOperationToDarwin(op, allowed)
		} else {
			opMask = platformDragOperationToDarwin(op, allowed)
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
	if !w.extDragActive && (closing || !w.live()) {
		return
	}
	w.extDragActive = false
	if !closing && !w.live() {
		return
	}
	if eh, ok := w.h.(platform.ExternalDragHandler); ok {
		eh.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
	}
}

func (w *window) prepareForDragOperation(sender objc.ID) bool {
	if !w.live() || sender == 0 {
		w.extDragActive = false
		return false
	}
	_, ok := w.h.(platform.ExternalDragHandler)
	return ok
}

func (w *window) performDragOperation(sender objc.ID) bool {
	w.extDragActive = false
	if !w.live() || sender == 0 {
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
		allowed := darwinDragOperationsToPlatform(uint64(send(sender, "draggingSourceOperationMask")))
		x, y := draggingViewLocation(w, sender)
		data, err := readPasteboardDataWithOptions(pb, formats, true)
		if err != nil {
			eh.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			return
		}
		op := eh.ExternalDrag(w, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragDrop,
			X:       x,
			Y:       y,
			Formats: formats,
			Allowed: allowed,
			Data:    data,
		})
		hasNonFile := data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.URLs) > 0 || len(data.Custom) > 0 || len(data.Files) == 0
		if !hasNonFile && len(data.Files) > 0 {
			accepted = platformFileDragOperationToDarwin(op, allowed) != nsDragOperationNone
		} else {
			accepted = platformDragOperationToDarwin(op, allowed) != nsDragOperationNone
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
	err := checkShellPath(ctx, "RevealFile", path)
	if err == nil {
		withPool(func() {
			urls := fileURLArray(path)
			if a.revealWorkspace != nil {
				a.revealWorkspace(urls)
				return
			}
			send(send(class("NSWorkspace"), "sharedWorkspace"), "activateFileViewerSelectingURLs:", urls)
		})
	}
	postDone(a.Post, done, err)
}

// TrashFile implements platform.ShellFiles with NSWorkspace
// recycleURLs:completionHandler:, which moves the file like Finder does.
func (a *app) TrashFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	assertMain("TrashFile")
	if err := checkShellPath(ctx, "TrashFile", path); err != nil {
		postDone(a.Post, done, err)
		return
	}
	report := func(err error) { postDone(a.Post, done, err) }
	withPool(func() {
		urls := fileURLArray(path)
		if a.trashWorkspace != nil {
			a.trashWorkspace(urls, report)
			return
		}
		block := objc.NewBlock(func(_ objc.Block, _ objc.ID, nsErr objc.ID) {
			report(nsErrorToError(nsErr, "failed to move file to Trash"))
		})
		send(send(class("NSWorkspace"), "sharedWorkspace"), "recycleURLs:completionHandler:", urls, block)
		block.Release()
	})
}

// checkShellPath validates path and checks ctx right before a host call made
// in the same main-thread turn.
func checkShellPath(ctx context.Context, op, path string) error {
	if err := validateOpenFileInput(ctx, path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err != nil {
		return fmt.Errorf("darwin: %s %q: %w", op, path, err)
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

// shareSession is one NSSharingServicePicker presentation. All fields are
// used on the main thread only.
type shareSession struct {
	win        *window
	picker     objc.ID // retained until a service is chosen or the session ends
	delegate   objc.ID // retained AmbiPlatformSharingDelegate, the key in app.shareSessions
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
	for _, ps := range a.sharePending {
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

func (a *app) enqueueShareCompletion(done func(error), err error) {
	if done == nil {
		return
	}
	a.shareCompletions = append(a.shareCompletions, shareCompletion{done: done, err: err})
	if a.running && !a.shuttingDown && !a.dead.Load() && !a.shareCompletionsPosted {
		a.shareCompletionsPosted = true
		a.Post(func() {
			a.shareCompletionsPosted = false
			a.drainShareCompletions()
		})
	}
}

// drainShareCompletions delivers decided Share results iteratively with a
// reentrancy guard so callbacks that call Share again cannot recurse.
func (a *app) drainShareCompletions() {
	if a == nil || a.drainingShareCompletions || len(a.shareCompletions) == 0 {
		return
	}
	a.drainingShareCompletions = true
	a.enterCallback()
	defer func() {
		a.leaveCallback()
		a.drainingShareCompletions = false
	}()
	for len(a.shareCompletions) > 0 {
		item := a.shareCompletions[0]
		a.shareCompletions[0] = shareCompletion{}
		a.shareCompletions = a.shareCompletions[1:]
		if len(a.shareCompletions) == 0 {
			a.shareCompletions = nil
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
		a.enqueueShareCompletion(done, platform.ErrCanceled)
		if !a.drainingShareCompletions && (!a.running || a.dead.Load()) {
			a.drainShareCompletions()
		}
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
	// The newest Share of a window wins: it ends a shown picker now, and an
	// earlier Share still encoding its image finds itself superseded.
	a.cancelShareSessionsForWindow(win)
	a.shareGen++
	gen := a.shareGen
	if a.shareLatest == nil {
		a.shareLatest = make(map[*window]uint64)
	}
	a.shareLatest[win] = gen
	if a.sharePending == nil {
		a.sharePending = make(map[uint64]*pendingShare)
	}
	img := data.Clipboard.Image
	ps := &pendingShare{win: win, img: img, done: done}
	if img != nil {
		ps.cancelCh = make(chan struct{})
	}
	a.sharePending[gen] = ps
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
	ps := a.sharePending[gen]
	if ps == nil {
		return
	}
	delete(a.sharePending, gen)
	ps.stopWait()
	if err := platform.ShellCanceled(ctx); err != nil {
		a.enqueueShareCompletion(done, err)
		return
	}
	if !shareWindowReady(win) || a.shareLatest[win] != gen {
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
		if a.shareSessions == nil {
			a.shareSessions = make(map[objc.ID]*shareSession)
		}
		a.shareSessions[delegate] = s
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
// plain text is given; Custom data is not shared.
func shareItems(d platform.ClipboardData, png []byte) (objc.ID, error) {
	items := send(class("NSMutableArray"), "array")
	if d.Text != "" {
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
	if a.shareSessions[s.delegate] != s {
		return
	}
	delete(a.shareSessions, s.delegate)
	if s.stopCancel != nil {
		s.stopCancel()
		s.stopCancel = nil
	}
	picker, service, delegate := s.picker, s.service, s.delegate
	s.picker, s.service, s.delegate = 0, 0, 0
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
	a.enqueueShareCompletion(s.done, err)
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
	s := a.shareSessions[delegate]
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
	if s := a.shareSessions[delegate]; s != nil {
		a.endShare(s, err)
	}
}

func (a *app) shareSourceWindow(delegate objc.ID) objc.ID {
	if s := a.shareSessions[delegate]; s != nil && shareWindowReady(s.win) {
		return s.win.nsWindow
	}
	return 0
}

func (a *app) cancelPendingShare(gen uint64, err error) {
	ps := a.sharePending[gen]
	if ps == nil {
		return
	}
	// Claim and unlink before calling stopWait or img.Cancel so any synchronous
	// reentrancy cannot settle this request a second time.
	delete(a.sharePending, gen)
	if a.shareLatest[ps.win] == gen {
		delete(a.shareLatest, ps.win)
	}
	ps.stopWait()
	a.cancelShareImageIfUnused(ps.img)
	a.enqueueShareCompletion(ps.done, err)
}

// cancelAllShareSessions cancels every active pending request and share
// session, then drains all decided completions iteratively without overwriting
// already-decided results.
func (a *app) cancelAllShareSessions() {
	if a == nil {
		return
	}
	clear(a.shareLatest)
	if len(a.sharePending) > 0 {
		gens := make([]uint64, 0, len(a.sharePending))
		for gen := range a.sharePending {
			gens = append(gens, gen)
		}
		for _, gen := range gens {
			a.cancelPendingShare(gen, platform.ErrCanceled)
		}
	}
	if len(a.shareSessions) > 0 {
		ended := make([]*shareSession, 0, len(a.shareSessions))
		for _, s := range a.shareSessions {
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
	delete(a.shareLatest, win)
	var pendingGens []uint64
	for gen, ps := range a.sharePending {
		if ps.win == win {
			pendingGens = append(pendingGens, gen)
		}
	}
	for _, gen := range pendingGens {
		a.cancelPendingShare(gen, platform.ErrCanceled)
	}
	var ended []*shareSession
	for _, s := range a.shareSessions {
		if s.win == win {
			ended = append(ended, s)
		}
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
