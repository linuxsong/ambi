//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"context"
	"strings"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const xdndConvertWait = time.Second

func (p *plat) outboundPost() func(func()) {
	if p.Services != nil {
		if post := p.Services.PostFunc(); post != nil {
			return post
		}
	}
	return p.Post
}

// OpenURL implements platform.Launcher by forwarding to Linux desktop services
// with the caller window formatted as an XDG portal "x11:<hex>" handle.
func (p *plat) OpenURL(ctx context.Context, rawURL string, from platform.Window, done func(error)) {
	post := p.outboundPost()
	svc := p.Services
	if svc == nil {
		p.outbound.SettleImmediate(ctx, post, done, platform.ErrUnavailable)
		return
	}
	parent := x11WindowHandle(from)
	p.outbound.RunOperation(ctx, post, done, func(opCtx context.Context) error {
		return svc.RunExternalURL(opCtx, rawURL, parent, "")
	})
}

// OpenFile implements platform.Launcher by forwarding to Linux desktop services
// with the caller window formatted as an XDG portal "x11:<hex>" handle.
func (p *plat) OpenFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	post := p.outboundPost()
	svc := p.Services
	if svc == nil {
		p.outbound.SettleImmediate(ctx, post, done, platform.ErrUnavailable)
		return
	}
	parent := x11WindowHandle(from)
	p.outbound.RunOperation(ctx, post, done, func(opCtx context.Context) error {
		return svc.RunExternalFile(opCtx, path, parent, "")
	})
}

// RevealFile implements platform.ShellFiles by forwarding to Linux desktop
// services with the caller window formatted as an XDG portal "x11:<hex>" handle.
func (p *plat) RevealFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	post := p.outboundPost()
	svc := p.Services
	if svc == nil {
		p.outbound.SettleImmediate(ctx, post, done, platform.ErrUnavailable)
		return
	}
	parent := x11WindowHandle(from)
	p.outbound.RunOperation(ctx, post, done, func(opCtx context.Context) error {
		return svc.RunRevealExternalFile(opCtx, path, parent, "")
	})
}

// TrashFile implements platform.ShellFiles by forwarding to Linux desktop
// services (Portal Trash / gio trash / FreeDesktop Trash).
func (p *plat) TrashFile(ctx context.Context, path string, _ platform.Window, done func(error)) {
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

// ShareSupport implements platform.ShareTarget; X11 desktop has no system share sheet.
func (p *plat) ShareSupport(_ platform.Window) platform.CapabilitySupport {
	return platform.CapabilityUnsupported
}

// Share implements platform.ShareTarget and asynchronously reports platform.ErrUnsupported.
func (p *plat) Share(ctx context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
	p.outbound.SettleImmediate(ctx, p.outboundPost(), done, platform.ErrUnsupported)
}

func x11WindowHandle(from platform.Window) string {
	if w, ok := from.(*window); ok && w != nil && !w.closed {
		return x11ParentWindowString(w.id)
	}
	return ""
}

func (w *window) initXDND() {
	if w.id == 0 || w.p.atoms.xdnd.xdndAware == 0 {
		return
	}
	ver := [1]uint64{xdndProtocolVersion}
	w.p.x.changeProperty(w.p.dpy, w.id, w.p.atoms.xdnd.xdndAware, xaAtom, 32, propModeReplace,
		(*byte)(unsafe.Pointer(&ver[0])), 1)
}

func (w *window) leaveExternalDrag() {
	eh, _ := w.h.(platform.ExternalDragHandler)
	w.xdnd.leave(w, eh)
}

type x11XDNDTransport struct {
	w *window
}

func (t x11XDNDTransport) readTypeList(source uint64) []uint64 {
	p := t.w.p
	data, typ, format, ok, tooLarge := p.getPropertyLimitedWithFormat(source, p.atoms.xdnd.xdndTypeList, false, 64<<10)
	if !ok || tooLarge || typ != xaAtom || format != 32 || len(data)%8 != 0 {
		return nil
	}
	return xdndParseAtomList(data)
}

func (t x11XDNDTransport) atomName(atom uint64) string {
	return t.w.p.atomName(atom)
}

func (t x11XDNDTransport) translateToLogical(rx, ry int32) (float32, float32, bool) {
	w := t.w
	p := w.p
	var cx, cy int32
	var child uint64
	if p.x.translateCoordinates(p.dpy, p.root, w.id, rx, ry, &cx, &cy, &child) == 0 {
		return 0, 0, false
	}
	return w.logical(cx), w.logical(cy), true
}

func (t x11XDNDTransport) sendStatus(source uint64, accept bool, op platform.DragOperation) {
	w := t.w
	p := w.p
	var flags int64 = 2 // bit 1: send XdndPosition events throughout the window
	var action uint64
	if accept {
		flags |= 1
		action = xdndActionToAtom(&p.atoms.xdnd, op)
	}
	var ev xEvent
	m := eventAs[xClientMessageEvent](&ev)
	m.Type = evClientMessage
	m.Display = p.dpy
	m.Window = source
	m.MessageType = p.atoms.xdnd.xdndStatus
	m.Format = 32
	m.Data = [5]int64{int64(w.id), flags, 0, 0, int64(action)}
	p.x.sendEvent(p.dpy, source, 0, 0, &ev)
	p.x.flush(p.dpy)
}

func (t x11XDNDTransport) sendFinished(source uint64, accepted bool, op platform.DragOperation) {
	w := t.w
	p := w.p
	var flags int64
	var action uint64
	if accepted {
		flags = 1
		action = xdndActionToAtom(&p.atoms.xdnd, op)
	}
	var ev xEvent
	m := eventAs[xClientMessageEvent](&ev)
	m.Type = evClientMessage
	m.Display = p.dpy
	m.Window = source
	m.MessageType = p.atoms.xdnd.xdndFinished
	m.Format = 32
	m.Data = [5]int64{int64(w.id), flags, int64(action), 0, 0}
	p.x.sendEvent(p.dpy, source, 0, 0, &ev)
	p.x.flush(p.dpy)
}

func isX11ClipboardDataEmpty(d platform.ClipboardData) bool {
	return !d.HasText &&
		d.Text == "" &&
		d.HTML == "" &&
		len(d.ImageBytes) == 0 &&
		len(d.Files) == 0 &&
		len(d.URLs) == 0 &&
		len(d.Custom) == 0
}

func (t x11XDNDTransport) readDroppedData(req xdndDropRequest, timestamp uint64) (platform.ClipboardData, error) {
	p := t.w.p
	a := &p.atoms
	var d platform.ClipboardData
	deadline := time.Now().Add(xdndConvertWait)
	readTarget := func(target uint64, maxBytes int) ([]byte, convStatus) {
		return p.convertSelectionForMax(a.xdnd.xdndSelection, target, p.currentSelectionProp(), timestamp, maxBytes, deadline)
	}

	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if req.hasURIList && a.xdnd.textURIList != 0 {
		data, st := readTarget(a.xdnd.textURIList, platform.MaxDataPackageBytes)
		switch st {
		case convTooLarge:
			recordErr(platform.ErrDataTooLarge)
		case convOK:
			if len(data) > 0 {
				files, urls, err := platform.ParseURIList(data)
				if err != nil {
					recordErr(err)
				} else {
					if len(files) > 0 {
						d.Files = files
					}
					if !req.hasGnome && len(urls) > 0 {
						d.URLs = urls
					}
				}
			}
		}
	}
	if req.hasGnome && len(d.Files) == 0 && a.xdnd.gnomeCopiedFiles != 0 {
		data, st := readTarget(a.xdnd.gnomeCopiedFiles, platform.MaxDataPackageBytes)
		switch st {
		case convTooLarge:
			recordErr(platform.ErrDataTooLarge)
		case convOK:
			if len(data) > 0 {
				files, _, err := platform.ParseGnomeCopiedFiles(data)
				if err != nil {
					recordErr(err)
				} else if len(files) > 0 {
					d.Files = files
				}
			}
		}
	}
	if req.textTarget != 0 {
		data, st := readTarget(req.textTarget, platform.MaxDataPackageBytes)
		switch st {
		case convTooLarge:
			recordErr(platform.ErrDataTooLarge)
		case convOK:
			d.HasText = true
			if len(data) > 0 {
				if req.textTarget == xaString {
					d.Text = latin1ToUTF8(data)
				} else {
					d.Text = strings.ToValidUTF8(string(data), "\uFFFD")
				}
			}
		}
	}
	if req.htmlTarget != 0 {
		data, st := readTarget(req.htmlTarget, platform.MaxDataPackageBytes)
		switch st {
		case convTooLarge:
			recordErr(platform.ErrDataTooLarge)
		case convOK:
			if len(data) > 0 {
				html, err := platform.DecodeClipboardHTMLBytes(data)
				if err != nil {
					recordErr(err)
				} else {
					d.HTML = html
				}
			}
		}
	}
	if req.imageTarget != 0 {
		data, st := readTarget(req.imageTarget, platform.MaxClipboardImageBytes)
		switch st {
		case convTooLarge:
			recordErr(platform.ErrDataTooLarge)
		case convOK:
			if len(data) > 0 {
				d.ImageBytes, d.ImageType = data, p.imageType(req.imageTarget)
			}
		}
	}
	if len(req.customTargets) > 0 {
		totalCustom := 0
		for _, ct := range req.customTargets {
			remaining := platform.MaxDataPackageBytes - totalCustom
			data, st := readTarget(ct.atom, remaining)
			if st == convTooLarge {
				d.Custom = nil
				recordErr(platform.ErrDataTooLarge)
				break
			}
			if st != convOK || len(data) == 0 {
				continue
			}
			totalCustom += len(data)
			if d.Custom == nil {
				d.Custom = make(map[string][]byte)
			}
			d.Custom[ct.name] = data
		}
	}
	if isX11ClipboardDataEmpty(d) && firstErr != nil {
		return d, firstErr
	}
	return d, nil
}

func (w *window) handleXDND(e *xClientMessageEvent) bool {
	if e.Format != 32 {
		return false
	}
	eh, _ := w.h.(platform.ExternalDragHandler)
	return w.xdnd.handleMessage(w, eh, &w.p.atoms.xdnd, e.MessageType, e.Data, x11XDNDTransport{w: w})
}
