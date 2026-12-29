package x11

import (
	"encoding/binary"
	"strconv"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	xdndProtocolVersion = 5
	xdndXAString        = 31
)

type xdndAtoms struct {
	xdndAware, xdndSelection                                     uint64
	xdndEnter, xdndPosition, xdndLeave, xdndDrop                 uint64
	xdndStatus, xdndFinished                                     uint64
	xdndActionCopy, xdndActionMove, xdndActionLink               uint64
	xdndActionAsk, xdndActionPrivate, xdndTypeList               uint64
	textURIList, gnomeCopiedFiles                                uint64
	utf8String, textPlainUTF8, textPlain, textHTML, textHTMLUTF8 uint64
	imagePNG, imageBMP, imageJPEG                                uint64
}

type xdndCustomTarget struct {
	atom uint64
	name string
}

type xdndDropRequest struct {
	formats       platform.ClipboardFormat
	hasURIList    bool
	hasGnome      bool
	textTarget    uint64
	htmlTarget    uint64
	imageTarget   uint64
	customTargets []xdndCustomTarget
}

type xdndDragState struct {
	active        bool
	source        uint64
	version       int64
	formats       platform.ClipboardFormat
	hasURIList    bool
	hasGnome      bool
	textTarget    uint64
	htmlTarget    uint64
	imageTarget   uint64
	customTargets []xdndCustomTarget
	lastX         float32
	lastY         float32
	lastAllowed   platform.DragOperation
	lastOp        platform.DragOperation
}

type xdndTransport interface {
	readTypeList(source uint64) []uint64
	atomName(atom uint64) string
	translateToLogical(rootX, rootY int32) (x, y float32, ok bool)
	sendStatus(source uint64, accept bool, op platform.DragOperation)
	sendFinished(source uint64, accepted bool, op platform.DragOperation)
	readDroppedData(req xdndDropRequest, timestamp uint64) (platform.ClipboardData, error)
}

func x11ParentWindowString(windowID uint64) string {
	if windowID == 0 {
		return ""
	}
	return "x11:" + strconv.FormatUint(windowID, 16)
}

func xdndDecodePackedPoint(packed int64) (rootX, rootY int32) {
	u := uint32(packed)
	return int32(int16(u >> 16)), int32(int16(u & 0xffff))
}

func xdndEnterInfo(data [5]int64) (source uint64, version int64, useTypeList bool, inline [3]uint64) {
	source = uint64(data[0])
	flags := uint64(data[1])
	version = int64((flags >> 24) & 0xff)
	useTypeList = flags&1 != 0
	inline = [3]uint64{uint64(data[2]), uint64(data[3]), uint64(data[4])}
	return source, version, useTypeList, inline
}

func xdndParseAtomList(raw []byte) []uint64 {
	n := len(raw) / 8
	if n == 0 {
		return nil
	}
	out := make([]uint64, 0, n)
	for i := range n {
		if a := binary.NativeEndian.Uint64(raw[i*8 : i*8+8]); a != 0 {
			out = append(out, a)
		}
	}
	return out
}

func xdndActionFromAtom(a *xdndAtoms, action uint64) platform.DragOperation {
	switch action {
	case 0, a.xdndActionCopy:
		return platform.DragCopy
	case a.xdndActionMove:
		return platform.DragMove
	case a.xdndActionLink:
		return platform.DragLink
	case a.xdndActionAsk:
		return platform.DragCopy | platform.DragMove | platform.DragLink
	default:
		return platform.DragNone
	}
}

func xdndActionToAtom(a *xdndAtoms, op platform.DragOperation) uint64 {
	switch {
	case op&platform.DragCopy != 0:
		return a.xdndActionCopy
	case op&platform.DragLink != 0:
		return a.xdndActionLink
	case op&platform.DragMove != 0:
		return a.xdndActionMove
	default:
		return 0
	}
}

func xdndConstrainOperation(op, allowed platform.DragOperation) platform.DragOperation {
	if allowed == 0 {
		return platform.DragNone
	}
	op &= allowed
	switch {
	case op&platform.DragCopy != 0:
		return platform.DragCopy
	case op&platform.DragLink != 0:
		return platform.DragLink
	case op&platform.DragMove != 0:
		return platform.DragMove
	default:
		return platform.DragNone
	}
}

func xdndConstrainFileOperation(op, allowed platform.DragOperation) platform.DragOperation {
	if allowed == 0 || allowed&platform.DragCopy == 0 {
		return platform.DragNone
	}
	if op&platform.DragCopy != 0 {
		return platform.DragCopy
	}
	return platform.DragNone
}

func (st *xdndDragState) reset() {
	*st = xdndDragState{}
}

func (st *xdndDragState) leave(w platform.Window, h platform.ExternalDragHandler) {
	if !st.active {
		st.reset()
		return
	}
	st.reset()
	if h != nil {
		h.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
	}
}

func xdndTextRank(a *xdndAtoms, atom uint64) int {
	switch atom {
	case 0:
		return 0
	case a.utf8String:
		return 4
	case a.textPlainUTF8:
		return 3
	case a.textPlain:
		return 2
	case xdndXAString:
		return 1
	default:
		return 0
	}
}

func xdndImageRank(a *xdndAtoms, atom uint64) int {
	switch atom {
	case 0:
		return 0
	case a.imagePNG:
		return 3
	case a.imageBMP:
		return 2
	case a.imageJPEG:
		return 1
	default:
		return 0
	}
}

func (st *xdndDragState) handleMessage(w platform.Window, h platform.ExternalDragHandler, a *xdndAtoms, msgType uint64, data [5]int64, tr xdndTransport) bool {
	switch msgType {
	case a.xdndEnter:
		source, version, useList, inline := xdndEnterInfo(data)
		if st.active {
			st.leave(w, h)
		}
		var offered []uint64
		if useList && source != 0 {
			offered = tr.readTypeList(source)
		}
		if len(offered) == 0 {
			for _, t := range inline {
				if t != 0 {
					offered = append(offered, t)
				}
			}
		}
		var hasURIList, hasGnome bool
		var textTarget, htmlTarget, imageTarget uint64
		var customTargets []xdndCustomTarget
		seenCustom := make(map[uint64]bool)
		const maxAtomNameLookups = 256
		atomLookups := 0
		for _, t := range offered {
			if t == 0 {
				continue
			}
			switch {
			case a.textURIList != 0 && t == a.textURIList:
				hasURIList = true
			case a.gnomeCopiedFiles != 0 && t == a.gnomeCopiedFiles:
				hasGnome = true
			case a.textHTML != 0 && t == a.textHTML:
				htmlTarget = t
			case a.textHTMLUTF8 != 0 && t == a.textHTMLUTF8:
				if htmlTarget == 0 {
					htmlTarget = t
				}
			case xdndTextRank(a, t) > 0:
				if xdndTextRank(a, t) > xdndTextRank(a, textTarget) {
					textTarget = t
				}
			case xdndImageRank(a, t) > 0:
				if xdndImageRank(a, t) > xdndImageRank(a, imageTarget) {
					imageTarget = t
				}
			default:
				if seenCustom[t] || len(customTargets) >= platform.MaxCustomFormatsPerPackage || atomLookups >= maxAtomNameLookups {
					continue
				}
				seenCustom[t] = true
				atomLookups++
				if name := tr.atomName(t); isX11CustomTargetName(name) {
					customTargets = append(customTargets, xdndCustomTarget{atom: t, name: name})
				}
			}
		}
		var formats platform.ClipboardFormat
		if hasURIList && !hasGnome {
			formats |= platform.ClipboardFiles | platform.ClipboardURLs
		} else if hasURIList || hasGnome {
			formats |= platform.ClipboardFiles
		}
		if textTarget != 0 {
			formats |= platform.ClipboardText
		}
		if htmlTarget != 0 {
			formats |= platform.ClipboardHTML
		}
		if imageTarget != 0 {
			formats |= platform.ClipboardImage
		}
		if len(customTargets) > 0 {
			formats |= platform.ClipboardCustom
		}
		st.active = true
		st.source = source
		st.version = min(version, xdndProtocolVersion)
		st.formats = formats
		st.hasURIList = hasURIList
		st.hasGnome = hasGnome
		st.textTarget = textTarget
		st.htmlTarget = htmlTarget
		st.imageTarget = imageTarget
		st.customTargets = customTargets
		return true

	case a.xdndPosition:
		source := uint64(data[0])
		if !st.active || (source != 0 && st.source != 0 && source != st.source) {
			if source != 0 {
				tr.sendStatus(source, false, platform.DragNone)
			}
			return true
		}
		rx, ry := xdndDecodePackedPoint(data[2])
		x, y, ok := tr.translateToLogical(rx, ry)
		if !ok {
			tr.sendStatus(st.source, false, platform.DragNone)
			return true
		}
		allowed := xdndActionFromAtom(a, uint64(data[4]))
		st.lastX, st.lastY, st.lastAllowed = x, y, allowed
		op := platform.DragNone
		if h != nil {
			rawOp := h.ExternalDrag(w, platform.ExternalDragEvent{
				Kind:       platform.ExternalDragMove,
				X:          x,
				Y:          y,
				Formats:    st.formats,
				Allowed:    allowed,
				AllowedSet: true,
			})
			isPureFile := st.formats&platform.ClipboardFiles != 0 && st.formats&(platform.ClipboardText|platform.ClipboardHTML|platform.ClipboardImage|platform.ClipboardCustom) == 0
			if isPureFile {
				op = xdndConstrainFileOperation(rawOp, allowed)
			} else {
				op = xdndConstrainOperation(rawOp, allowed)
			}
		}
		st.lastOp = op
		tr.sendStatus(st.source, op != platform.DragNone, op)
		return true

	case a.xdndLeave:
		source := uint64(data[0])
		if st.active && (source == 0 || st.source == 0 || source == st.source) {
			st.leave(w, h)
		}
		return true

	case a.xdndDrop:
		source := uint64(data[0])
		if !st.active || (source != 0 && st.source != 0 && source != st.source) {
			if source != 0 {
				tr.sendFinished(source, false, platform.DragNone)
			}
			return true
		}
		req := xdndDropRequest{
			formats:       st.formats,
			hasURIList:    st.hasURIList,
			hasGnome:      st.hasGnome,
			textTarget:    st.textTarget,
			htmlTarget:    st.htmlTarget,
			imageTarget:   st.imageTarget,
			customTargets: st.customTargets,
		}
		formats := st.formats
		allowed := st.lastAllowed
		x, y := st.lastX, st.lastY
		targetSrc := st.source
		version := st.version
		st.reset()

		dropTime := uint64(data[2])
		if version < 1 {
			dropTime = 0
		}
		dropData, err := tr.readDroppedData(req, dropTime)
		if err != nil {
			if h != nil {
				h.ExternalDrag(w, platform.ExternalDragEvent{Kind: platform.ExternalDragLeave})
			}
			tr.sendFinished(targetSrc, false, platform.DragNone)
			return true
		}
		isFileDrop := req.hasGnome || len(dropData.Files) > 0
		if !isFileDrop && req.hasURIList {
			formats &^= platform.ClipboardFiles
			if len(dropData.URLs) == 0 {
				formats &^= platform.ClipboardURLs
			}
		}
		hasNonFile := dropData.HasText || dropData.Text != "" || dropData.HTML != "" || len(dropData.ImageBytes) > 0 || len(dropData.Custom) > 0 || len(dropData.URLs) > 0 || len(dropData.Files) == 0
		pureFileDrop := !hasNonFile && isFileDrop
		op := platform.DragNone
		if h != nil {
			rawOp := h.ExternalDrag(w, platform.ExternalDragEvent{
				Kind:       platform.ExternalDragDrop,
				X:          x,
				Y:          y,
				Formats:    formats,
				Allowed:    allowed,
				AllowedSet: true,
				Data:       dropData,
			})
			if pureFileDrop {
				op = xdndConstrainFileOperation(rawOp, allowed)
			} else {
				op = xdndConstrainOperation(rawOp, allowed)
			}
		}
		tr.sendFinished(targetSrc, op != platform.DragNone, op)
		return true
	}
	return false
}
