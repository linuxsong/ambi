//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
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

func (p *Platform) outboundPost() func(func()) {
	if p.Services != nil {
		if post := p.Services.PostFunc(); post != nil {
			return post
		}
	}
	return p.Post
}

func (p *Platform) launchWithActivation(
	ctx context.Context,
	from platform.Window,
	done func(error),
	op func(opCtx context.Context, svc *linuxdesktop.Services, token string) error,
) {
	post := p.outboundPost()
	h, ok := p.outbound.Begin(ctx, post, done)
	if !ok {
		return
	}
	svc := p.Services
	if svc == nil {
		h.Settle(platform.ErrUnavailable, post)
		return
	}
	opCtx, stop := p.outbound.OperationContext(ctx)
	var stopOnce sync.Once
	stopCtx := func() { stopOnce.Do(stop) }
	p.requestExternalActivationToken(opCtx, from, func(token string, canceled bool) {
		if canceled || opCtx.Err() != nil {
			stopCtx()
			h.Settle(platform.ErrCanceled, post)
			return
		}
		// Keep h tracked across handoff so DrainOnShutdown preserves real settled
		// results while still settling unanswered operations with ErrCanceled.
		go func() {
			defer stopCtx()
			h.Settle(op(opCtx, svc, token), post)
		}()
	})
}

// OpenURL implements platform.Launcher, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services (Portal OpenURI / xdg-open).
func (p *Platform) OpenURL(ctx context.Context, rawURL string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(opCtx context.Context, svc *linuxdesktop.Services, token string) error {
		return svc.RunExternalURL(opCtx, rawURL, "", token)
	})
}

// OpenFile implements platform.Launcher, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services (Portal OpenURI / xdg-open).
func (p *Platform) OpenFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(opCtx context.Context, svc *linuxdesktop.Services, token string) error {
		return svc.RunExternalFile(opCtx, path, "", token)
	})
}

// RevealFile implements platform.ShellFiles, requesting an xdg_activation_token_v1
// when available and forwarding to Linux desktop services.
func (p *Platform) RevealFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	p.launchWithActivation(ctx, from, done, func(opCtx context.Context, svc *linuxdesktop.Services, token string) error {
		return svc.RunRevealExternalFile(opCtx, path, "", token)
	})
}

// TrashFile implements platform.ShellFiles by forwarding to Linux desktop services.
func (p *Platform) TrashFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
	post := p.outboundPost()
	svc := p.Services
	if svc == nil {
		p.outbound.SettleImmediate(ctx, post, done, platform.ErrUnavailable)
		return
	}
	p.outbound.RunOperation(ctx, post, done, func(opCtx context.Context) error {
		return svc.RunTrashExternalFile(opCtx, path)
	})
}

// ShareSupport implements platform.ShareTarget; Wayland desktop has no system share sheet.
func (p *Platform) ShareSupport(_ platform.Window) platform.CapabilitySupport {
	return platform.CapabilityUnsupported
}

// Share implements platform.ShareTarget and asynchronously reports platform.ErrUnsupported.
func (p *Platform) Share(ctx context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
	p.outbound.SettleImmediate(ctx, p.outboundPost(), done, platform.ErrUnsupported)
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
	if allowed == 0 {
		return platform.DragNone
	}
	op &= allowed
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
	if allowed == 0 || allowed&platform.DragCopy == 0 {
		return platform.DragNone
	}
	if op&platform.DragCopy != 0 {
		return platform.DragCopy
	}
	return platform.DragNone
}

func platformDragOperationToWL(op, allowed platform.DragOperation) (supported, preferred uint32) {
	if allowed == 0 {
		return wlDndActionNone, wlDndActionNone
	}
	masked := op & allowed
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
	if s.p != nil && o.proxy != 0 {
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
	if offer == nil || !w.acceptsVisibleInput() {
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
	if s.offerVersion(d.offer) < 3 || !d.offer.hasSourceActions {
		allowed = platform.DragCopy
	}
	d.formats = formats
	d.allowed = allowed

	op := platform.DragNone
	if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
		rawOp := eh.ExternalDrag(d.window, platform.ExternalDragEvent{
			Kind:       platform.ExternalDragMove,
			X:          d.x,
			Y:          d.y,
			Formats:    formats,
			Allowed:    allowed,
			AllowedSet: true,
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
	s.p.flushDisplay()
}

func (s *inputSeat) dragLeave() {
	s.dropDrag()
}

func (s *inputSeat) dropDrag() {
	d := s.drag
	s.drag = seatDragState{}
	if d.window != nil && !d.window.closed {
		if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
			eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
		}
	}
	s.releaseOffer(d.offer)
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
		p.flushDisplay()
		return
	}

	started, err := p.readOfferAsyncWithOptions(d.offer, d.formats, waylandDragReadWait, waylandDragReadWait, true, func(data platform.ClipboardData, readErr error) {
		s.completeDragDrop(d, data, readErr)
	})
	if !started || err != nil {
		emitLeave()
		s.releaseOffer(d.offer)
		p.flushDisplay()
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
		hasNonFile := data.HasText || data.Text != "" || data.HTML != "" || len(data.ImageBytes) > 0 || len(data.Custom) > 0 || len(data.URLs) > 0 || len(data.Files) == 0
		if eh, ok := d.window.handler.(platform.ExternalDragHandler); ok {
			if !hasNonFile && isFileDrop && d.op != platform.DragCopy {
				eh.ExternalDrag(d.window, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			} else {
				// Drop can re-hit-test and negotiate again. Only the confirmed
				// operation is legal, even if the source originally offered both.
				op := eh.ExternalDrag(d.window, platform.ExternalDragEvent{
					Kind:        platform.ExternalDragDrop,
					X:           d.x,
					Y:           d.y,
					Formats:     dropFormats,
					Allowed:     d.allowed,
					AllowedSet:  true,
					ConfirmedOp: d.op,
					Data:        data,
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
		p.flushDisplay()
	}
}
