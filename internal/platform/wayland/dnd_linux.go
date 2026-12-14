//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	wlDndActionNone uint32 = 0
	wlDndActionCopy uint32 = 1
	wlDndActionMove uint32 = 2
	wlDndActionAsk  uint32 = 4

	waylandDragReadWait = time.Second
)

var _ = (*Platform)(nil)

type seatDragState struct {
	offer    *selectionOffer
	window   *window
	serial   uint32
	x, y     float32
	accepted bool
	mime     string
	formats  platform.ClipboardFormat
	allowed  platform.DragOperation
	op       platform.DragOperation
}

type pendingOutboundItem struct {
	p       *Platform
	done    func(error)
	err     error
	claimed atomic.Bool
}

func (p *Platform) trackOutbound(done func(error), defaultErr error) *pendingOutboundItem {
	if done == nil || p.shuttingDown || p.dead {
		return nil
	}
	item := &pendingOutboundItem{p: p, done: done, err: defaultErr}
	if p.pendingOutbound == nil {
		p.pendingOutbound = make(map[*pendingOutboundItem]struct{})
	}
	p.pendingOutbound[item] = struct{}{}
	return item
}

func (p *Platform) scheduleOutboundErr(done func(error), err error) {
	item := p.trackOutbound(done, err)
	if item == nil {
		return
	}
	p.Post(func() { p.deliverOutbound(item, item.err) })
}

func (p *Platform) scheduleOutboundItem(item *pendingOutboundItem, err error) {
	if item == nil {
		return
	}
	item.err = err
	p.Post(func() { p.deliverOutbound(item, err) })
}

func (p *Platform) claimOutbound(item *pendingOutboundItem) func(error) {
	if item == nil || !item.claimed.CompareAndSwap(false, true) {
		return nil
	}
	if p.pendingOutbound != nil {
		delete(p.pendingOutbound, item)
	}
	return item.done
}

func (p *Platform) deliverOutbound(item *pendingOutboundItem, err error) {
	if done := p.claimOutbound(item); done != nil {
		done(err)
	}
}

func (p *Platform) flushPendingOutbound() {
	if len(p.pendingOutbound) == 0 {
		return
	}
	pending := make([]*pendingOutboundItem, 0, len(p.pendingOutbound))
	for item := range p.pendingOutbound {
		pending = append(pending, item)
	}
	for _, item := range pending {
		p.deliverOutbound(item, item.err)
	}
}

func (p *Platform) guardOutbound(ctx context.Context, done func(error)) bool {
	if done == nil {
		return false
	}
	if p.shuttingDown || p.dead {
		// Shutdown drain rejects late retries synchronously without queueing or
		// calling done so terminating callbacks cannot re-populate pendingOutbound.
		return false
	}
	if p.quit.Load() {
		p.scheduleOutboundErr(done, platform.ErrCanceled)
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		p.scheduleOutboundErr(done, platform.ErrCanceled)
		return false
	}
	if p.Services == nil {
		p.scheduleOutboundErr(done, platform.ErrUnavailable)
		return false
	}
	return true
}

func (p *Platform) launchWithActivation(ctx context.Context, from platform.Window, done func(error), send func(token string, done func(error))) {
	if !p.guardOutbound(ctx, done) {
		return
	}
	item := p.trackOutbound(done, platform.ErrCanceled)
	p.requestExternalActivationToken(ctx, from, func(token string, canceled bool) {
		if canceled {
			p.scheduleOutboundItem(item, platform.ErrCanceled)
			return
		}
		// Hand off to Services and untrack from pendingOutbound so shutdown never overwrites
		// results already queued or in flight.
		if claimed := p.claimOutbound(item); claimed != nil {
			send(token, claimed)
		}
	})
}

// OpenURL implements platform.Launcher, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services (Portal OpenURI / xdg-open).
func (p *Platform) OpenURL(ctx context.Context, rawURL string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(token string, done func(error)) {
		p.Services.OpenExternalURL(ctx, rawURL, "", token, done)
	})
}

// OpenFile implements platform.Launcher, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services (Portal OpenURI / xdg-open).
func (p *Platform) OpenFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(token string, done func(error)) {
		p.Services.OpenExternalFile(ctx, path, "", token, done)
	})
}

// RevealFile implements platform.ShellFiles, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services.
func (p *Platform) RevealFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(token string, done func(error)) {
		p.Services.RevealExternalFile(ctx, path, "", token, done)
	})
}

// TrashFile implements platform.ShellFiles by forwarding to Linux desktop services.
func (p *Platform) TrashFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	if !p.guardOutbound(ctx, done) {
		return
	}
	p.Services.TrashExternalFile(ctx, path, done)
}

// ShareSupport implements platform.ShareTarget; Wayland desktop has no system share sheet.
func (p *Platform) ShareSupport(_ platform.Window) platform.CapabilitySupport {
	return platform.CapabilityUnsupported
}

// Share implements platform.ShareTarget and asynchronously reports platform.ErrUnsupported.
func (p *Platform) Share(ctx context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
	if done == nil {
		return
	}
	err := platform.ErrUnsupported
	if p.shuttingDown || p.dead || p.quit.Load() || (ctx != nil && ctx.Err() != nil) {
		err = platform.ErrCanceled
	}
	p.scheduleOutboundErr(done, err)
}

func wlDndActionsToPlatform(actions uint32) platform.DragOperation {
	var allowed platform.DragOperation
	if actions&wlDndActionCopy != 0 {
		allowed |= platform.DragCopy
	}
	if actions&wlDndActionMove != 0 {
		allowed |= platform.DragMove
	}
	if actions&wlDndActionAsk != 0 {
		allowed |= platform.DragCopy | platform.DragMove
	}
	return allowed
}

func constrainWaylandDragOp(op, allowed platform.DragOperation) platform.DragOperation {
	if allowed != 0 {
		op &= allowed
	}
	switch {
	case op&platform.DragCopy != 0:
		return platform.DragCopy
	case op&platform.DragLink != 0:
		return platform.DragCopy
	case op&platform.DragMove != 0:
		return platform.DragMove
	default:
		return platform.DragNone
	}
}

func constrainWaylandFileDragOp(op, allowed platform.DragOperation) platform.DragOperation {
	if allowed != 0 && allowed&platform.DragCopy == 0 {
		return platform.DragNone
	}
	if op&platform.DragCopy != 0 {
		return platform.DragCopy
	}
	return platform.DragNone
}

func platformDragOperationToWL(op, allowed platform.DragOperation) (supported, preferred uint32) {
	masked := op
	if allowed != 0 {
		masked &= allowed
	}
	if masked&platform.DragLink != 0 {
		masked |= platform.DragCopy
	}
	chosen := constrainWaylandDragOp(masked, allowed)
	if chosen == platform.DragNone {
		return wlDndActionNone, wlDndActionNone
	}
	if masked&platform.DragCopy != 0 {
		supported |= wlDndActionCopy
	}
	if masked&platform.DragMove != 0 {
		supported |= wlDndActionMove
	}
	switch chosen {
	case platform.DragCopy:
		preferred = wlDndActionCopy
		supported |= wlDndActionCopy
	case platform.DragMove:
		preferred = wlDndActionMove
		supported |= wlDndActionMove
	}
	return supported, preferred
}

func (s *inputSeat) releaseOffer(o *selectionOffer) {
	if o == nil {
		return
	}
	o.destroyed = true
	if s.p != nil && s.p.client != nil && o.proxy != 0 && !s.p.skipNativeCleanup() {
		s.p.release(o.proxy, 2)
	}
	o.proxy = 0
}

func (s *inputSeat) sendDataOfferAccept(offer *selectionOffer, serial uint32, mime string) {
	if offer == nil || offer.proxy == 0 || s.p == nil || s.p.client == nil {
		return
	}
	if mime == "" {
		s.p.send(offer.proxy, 0, uintptr(serial), 0)
		return
	}
	b := append([]byte(mime), 0)
	var pin runtime.Pinner
	pin.Pin(&b[0])
	s.p.send(offer.proxy, 0, uintptr(serial), uintptr(unsafe.Pointer(&b[0])))
	pin.Unpin()
}

func (s *inputSeat) sendDataOfferActions(offer *selectionOffer, supported, preferred uint32) {
	if offer == nil || offer.proxy == 0 || s.p == nil || s.p.client == nil {
		return
	}
	if s.p.client.version(offer.proxy) >= 3 {
		s.p.send(offer.proxy, 4, uintptr(supported), uintptr(preferred))
	}
}

func (s *inputSeat) dragEnter(serial uint32, surface uintptr, x, y float32, offerProxy uintptr) {
	s.dropDrag()
	var offer *selectionOffer
	if offerProxy != 0 {
		offer = s.offers[offerProxy]
		delete(s.offers, offerProxy)
	}
	w := s.p.windows[surface]
	if offer == nil || w == nil || w.closed {
		s.releaseOffer(offer)
		return
	}
	s.drag = seatDragState{
		offer:  offer,
		window: w,
		serial: serial,
		x:      x,
		y:      y,
	}
	s.evaluateDragMove()
}

func (s *inputSeat) dragMotion(x, y float32) {
	if s.drag.offer == nil {
		return
	}
	s.drag.x, s.drag.y = x, y
	s.evaluateDragMove()
}

func isPureWaylandFileOffer(info waylandOfferInfo) bool {
	if info.formats&platform.ClipboardFiles == 0 {
		return false
	}
	return info.formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardCustom) == 0
}

func (s *inputSeat) offerVersion(offer *selectionOffer) uint32 {
	if offer == nil || offer.proxy == 0 || s.p == nil || s.p.client == nil || s.p.client.version == nil {
		return 1
	}
	return s.p.client.version(offer.proxy)
}

func (s *inputSeat) evaluateDragMove() {
	d := &s.drag
	if d.offer == nil || d.window == nil || d.window.closed {
		return
	}
	info := classifyWaylandOffer(d.offer.types)
	formats := info.formats
	mime := info.dragAcceptMIME()
	allowed := wlDndActionsToPlatform(d.offer.sourceActions)
	if s.offerVersion(d.offer) < 3 || allowed == 0 {
		allowed = platform.DragCopy
	}
	d.formats = formats
	d.allowed = allowed

	op := platform.DragNone
	if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
		rawOp := eh.ExternalDrag(d.window, platform.ExternalDragEvent{
			Kind:    platform.ExternalDragMove,
			X:       d.x,
			Y:       d.y,
			Formats: formats,
			Allowed: allowed,
		})
		if isPureWaylandFileOffer(info) {
			op = constrainWaylandFileDragOp(rawOp, allowed)
		} else {
			op = constrainWaylandDragOp(rawOp, allowed)
		}
	}
	d.op = op
	if op == platform.DragNone || mime == "" {
		d.accepted = false
		d.mime = ""
		s.sendDataOfferAccept(d.offer, d.serial, "")
		s.sendDataOfferActions(d.offer, wlDndActionNone, wlDndActionNone)
	} else {
		d.accepted = true
		d.mime = mime
		s.sendDataOfferAccept(d.offer, d.serial, mime)
		sup, pref := platformDragOperationToWL(op, allowed)
		s.sendDataOfferActions(d.offer, sup, pref)
	}
	if s.p != nil && s.p.display != 0 && s.p.client != nil && s.p.client.flush != nil {
		s.p.client.flush(s.p.display)
	}
}

func (s *inputSeat) dragLeave() {
	s.dropDrag()
}

func (s *inputSeat) dropDrag() {
	s.dropDragWithClosed(false)
}

func (s *inputSeat) dropDragForClose() {
	s.dropDragWithClosed(true)
}

func (s *inputSeat) dropDragWithClosed(closing bool) {
	d := s.drag
	s.drag = seatDragState{}
	if d.window != nil && (closing || !d.window.closed) {
		if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
			eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		}
	}
	s.releaseOffer(d.offer)
}

func (s *inputSeat) windowLeftDrag(w *window) {
	if s.drag.window == w {
		s.dropDrag()
	}
}

func (s *inputSeat) windowLeftDragForClose(w *window) {
	if s.drag.window == w {
		s.dropDragForClose()
	}
}

func (d seatDragState) actionConfirmed(version uint32) bool {
	if version < 3 {
		return d.op == platform.DragCopy
	}
	// Hover advertises one operation. Ignore stale confirmations for an
	// operation the destination no longer accepts.
	_, preferred := platformDragOperationToWL(d.op, d.allowed)
	return preferred != wlDndActionNone && d.offer.action == preferred
}

func (s *inputSeat) dragDrop() {
	d := s.drag
	s.drag = seatDragState{}
	emitLeave := func() {
		if d.window != nil && !d.window.closed {
			if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
				eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			}
		}
	}
	p := s.p
	if d.offer == nil || d.window == nil || d.window.closed || !d.accepted || d.mime == "" ||
		!d.actionConfirmed(s.offerVersion(d.offer)) {
		emitLeave()
		s.releaseOffer(d.offer)
		if p != nil && p.display != 0 && p.client != nil && p.client.flush != nil {
			p.client.flush(p.display)
		}
		return
	}

	started, err := p.readOfferAsyncWithOptions(d.offer, d.formats, waylandDragReadWait, waylandDragReadWait, true, func(data platform.ClipboardData, readErr error) {
		s.completeDragDrop(d, data, readErr)
	})
	if !started || err != nil {
		emitLeave()
		s.releaseOffer(d.offer)
		if p != nil && p.display != 0 && p.client != nil && p.client.flush != nil {
			p.client.flush(p.display)
		}
	}
}

func (s *inputSeat) completeDragDrop(d seatDragState, data platform.ClipboardData, readErr error) {
	p := s.p
	ver := s.offerVersion(d.offer)
	var accepted bool
	if readErr == nil && d.window != nil && !d.window.closed && d.offer != nil && !d.offer.destroyed && d.actionConfirmed(ver) {
		info := classifyWaylandOffer(d.offer.types)
		dropFormats := d.formats
		isFileDrop := len(data.Files) > 0 || info.portalMIME != "" || info.gnomeMIME != ""
		if !isFileDrop && info.uriListMIME != "" {
			dropFormats &^= platform.ClipboardFiles
			if len(data.URLs) == 0 {
				dropFormats &^= platform.ClipboardURLs
			}
		}
		hasNonFile := data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.Custom) > 0 || len(data.URLs) > 0 || len(data.Files) == 0
		if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
			if !hasNonFile && isFileDrop && d.op != platform.DragCopy {
				eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			} else {
				// Drop can re-hit-test and negotiate again. Only the confirmed
				// operation is legal, even if the source originally offered both.
				op := eh.ExternalDrag(d.window, platform.ExternalDragEvent{
					Kind:    platform.ExternalDragDrop,
					X:       d.x,
					Y:       d.y,
					Formats: dropFormats,
					Allowed: d.op,
					Data:    data,
				})
				accepted = op&d.op != 0
			}
		}
	} else if d.window != nil && !d.window.closed {
		if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
			eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		}
	}
	if d.offer != nil && d.offer.proxy != 0 && p != nil && p.client != nil {
		if accepted && ver >= 3 && d.actionConfirmed(ver) {
			p.send(d.offer.proxy, 3) // wl_data_offer.finish
		}
		s.releaseOffer(d.offer)
		if p.display != 0 && p.client.flush != nil {
			p.client.flush(p.display)
		}
	}
}
