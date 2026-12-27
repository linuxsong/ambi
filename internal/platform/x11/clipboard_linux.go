//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"encoding/binary"
	"errors"
	"maps"
	"slices"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// The CLIPBOARD selection (ICCCM 2; ADR-024). The helper window owns it and
// the event loop answers SelectionRequests. A request for an image still
// encoding is answered when encoding ends; data larger than one request is
// sent INCR.

const (
	// incrTimeout ends an INCR transfer whose requestor stops reading.
	incrTimeout = 5 * time.Second
	// incrChunkMax bounds an INCR chunk below maxPropBytes, so that one
	// requestor does not hold the connection for long.
	incrChunkMax = 1 << 20
	// imageReadWait is how long reading waits for another client's image,
	// which it may encode on request.
	imageReadWait = 3 * time.Second
)

var errImageNotProvided = errors.New("x11: the clipboard owner did not provide the image")

// clipboard is what this application offers on CLIPBOARD.
type clipboard struct {
	owned         bool // the helper still owns CLIPBOARD for this content
	text          string
	hasText       bool
	html          string
	urls          []string
	files         []string
	custom        map[string][]byte
	customAtoms   []uint64
	customTargets map[uint64]string
	image         platform.PendingImage
	sensitive     bool
}

func (c *clipboard) formats() platform.ClipboardFormat {
	var f platform.ClipboardFormat
	if c.hasText {
		f |= platform.ClipboardText
	}
	if c.html != "" {
		f |= platform.ClipboardHTML
	}
	if c.image != nil {
		f |= platform.ClipboardImage
	}
	if len(c.urls) > 0 {
		f |= platform.ClipboardURLs
	}
	if len(c.files) > 0 {
		f |= platform.ClipboardFiles
	}
	if len(c.custom) > 0 {
		f |= platform.ClipboardCustom
	}
	return f
}

// selRequest is a SelectionRequest being answered.
type selRequest struct {
	requestor, selection, target, property, time uint64
}

// clipWait is an image/png request waiting for its image to encode. It
// keeps that image even after the clipboard is replaced: the request asked
// for the content of its time.
type clipWait struct {
	req   selRequest
	image platform.PendingImage
}

// incrSend is an outgoing INCR transfer (ICCCM 2.7.2): each time the
// requestor deletes the property, the next chunk replaces it; an empty
// chunk ends the transfer.
type incrSend struct {
	requestor, property, typ uint64
	data                     []byte
	deadline                 time.Time
}

// WriteClipboard implements platform.Platform.
func (p *plat) WriteClipboard(text string) { _ = p.WriteClipboardText(text) }

// WriteClipboardText writes a text selection, including empty text.
func (p *plat) WriteClipboardText(text string) error {
	return p.writeClipboardData(platform.ClipboardData{Text: text}, true)
}

// WriteClipboardData implements platform.Clipboard.
func (p *plat) WriteClipboardData(d platform.ClipboardData) error {
	return p.writeClipboardData(d, d.HasText || d.Text != "")
}

func (p *plat) writeClipboardData(d platform.ClipboardData, hasText bool) error {
	if err := platform.ValidateClipboardData(d); err != nil {
		return err
	}
	c := clipboard{
		text:      d.Text,
		hasText:   hasText,
		html:      d.HTML,
		urls:      slices.Clone(d.URLs),
		files:     slices.Clone(d.Files),
		custom:    platform.CloneCustomMap(d.Custom),
		image:     d.Image,
		sensitive: d.Sensitive,
	}
	if len(c.custom) > 0 {
		c.customTargets = make(map[uint64]string, len(c.custom))
		for _, k := range slices.Sorted(maps.Keys(c.custom)) {
			atom := p.x.internAtom(p.dpy, k, 0)
			if atom != 0 {
				c.customTargets[atom] = k
				c.customAtoms = append(c.customAtoms, atom)
				p.cacheAtomName(atom, k)
			}
		}
	}
	return p.writeClipboard(c)
}

// writeClipboard takes ownership of CLIPBOARD for c.
func (p *plat) writeClipboard(c clipboard) error {
	p.x.setSelectionOwner(p.dpy, p.atoms.clipboard, p.helper, 0)
	if p.x.getSelectionOwner(p.dpy, p.atoms.clipboard) != p.helper {
		return errors.New("x11: could not acquire clipboard ownership")
	}
	p.dropClipboard()
	c.owned = true
	p.clip = c
	if img := c.image; img != nil {
		go func() {
			<-img.Done()
			p.Post(p.answerWaiting) // dropped after shutdown, which answers itself
		}()
	}
	p.x.flush(p.dpy)
	return nil
}

// dropClipboard forgets the offered content. Its image is canceled unless a
// request still waits for it.
func (p *plat) dropClipboard() {
	if img := p.clip.image; img != nil &&
		!slices.ContainsFunc(p.clipWaits, func(w clipWait) bool { return w.image == img }) {
		img.Cancel()
	}
	p.clip = clipboard{}
}

// ClearClipboard implements platform.Clipboard: CLIPBOARD gets no owner,
// whoever owned it.
func (p *plat) ClearClipboard() error {
	p.x.setSelectionOwner(p.dpy, p.atoms.clipboard, 0, 0)
	p.dropClipboard()
	p.x.flush(p.dpy)
	return nil
}

// OwnsClipboard implements platform.Clipboard.
func (p *plat) OwnsClipboard() bool {
	return p.clip.owned && p.x.getSelectionOwner(p.dpy, p.atoms.clipboard) == p.helper
}

// ClipboardFormats implements platform.Clipboard. For another owner it
// converts TARGETS, waiting up to one second.
func (p *plat) ClipboardFormats() platform.ClipboardFormat {
	owner := p.x.getSelectionOwner(p.dpy, p.atoms.clipboard)
	switch {
	case owner == 0:
		return 0
	case owner == p.helper && p.clip.owned:
		return p.clip.formats()
	}
	data, typ, format, st := p.convertSelectionWithTypeForMax(p.atoms.clipboard, p.atoms.targets, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, time.Now().Add(time.Second))
	switch st {
	case convRefused:
		return platform.ClipboardText // owners predating TARGETS offer text
	case convTimeout, convTooLarge:
		return 0
	}
	if typ != xaAtom || format != 32 || len(data)%8 != 0 {
		return 0
	}
	return p.analyzeTargets(atomList(data)).formats
}

type x11TargetInfo struct {
	formats     platform.ClipboardFormat
	textTarget  uint64
	htmlTarget  uint64
	imageTarget uint64
	hasURIList  bool
	hasGnome    bool
	custom      []xdndCustomTarget
}

func (p *plat) analyzeTargets(targets []uint64) x11TargetInfo {
	var info x11TargetInfo
	a := &p.atoms
	for _, t := range []uint64{a.utf8String, a.textPlainUTF8, a.xdnd.textPlain, a.text, xaString} {
		if t != 0 && slices.Contains(targets, t) {
			info.formats |= platform.ClipboardText
			info.textTarget = t
			break
		}
	}
	for _, t := range []uint64{a.textHTML, a.textHTMLUTF8} {
		if t != 0 && slices.Contains(targets, t) {
			info.formats |= platform.ClipboardHTML
			info.htmlTarget = t
			break
		}
	}
	for _, t := range []uint64{a.imagePNG, a.imageBMP, a.imageJPEG} {
		if t != 0 && slices.Contains(targets, t) {
			info.formats |= platform.ClipboardImage
			info.imageTarget = t
			break
		}
	}
	if a.xdnd.gnomeCopiedFiles != 0 && slices.Contains(targets, a.xdnd.gnomeCopiedFiles) {
		info.formats |= platform.ClipboardFiles
		info.hasGnome = true
	}
	if a.xdnd.textURIList != 0 && slices.Contains(targets, a.xdnd.textURIList) {
		info.hasURIList = true
		if info.hasGnome {
			info.formats |= platform.ClipboardFiles
		} else {
			info.formats |= platform.ClipboardFiles | platform.ClipboardURLs
		}
	}
	seenCustom := make(map[uint64]bool)
	const maxAtomNameLookups = 256
	atomLookups := 0
	for _, t := range targets {
		if t == 0 || seenCustom[t] || t == a.targets || t == a.utf8String || t == a.textPlainUTF8 ||
			t == a.xdnd.textPlain || t == a.text || t == xaString || t == a.textHTML || t == a.textHTMLUTF8 || t == a.imagePNG ||
			t == a.imageBMP || t == a.imageJPEG || t == a.passwordHint ||
			t == a.xdnd.textURIList || t == a.xdnd.gnomeCopiedFiles || t == a.incr {
			continue
		}
		seenCustom[t] = true
		if atomLookups >= maxAtomNameLookups {
			break
		}
		atomLookups++
		if name := p.atomName(t); isX11CustomTargetName(name) {
			info.formats |= platform.ClipboardCustom
			info.custom = append(info.custom, xdndCustomTarget{atom: t, name: name})
			if len(info.custom) > platform.MaxCustomFormatsPerPackage {
				break
			}
		}
	}
	return info
}

// targetFormats returns the formats a TARGETS list offers and the image
// target to read: PNG, else BMP, else JPEG.
func (p *plat) targetFormats(targets []uint64) (f platform.ClipboardFormat, image uint64) {
	info := p.analyzeTargets(targets)
	return info.formats, info.imageTarget
}

// ReadClipboard implements platform.Platform: our own text directly,
// otherwise CLIPBOARD converted to UTF8_STRING (falling back to STRING),
// waiting up to one second.
func (p *plat) ReadClipboard() (string, bool) {
	owner := p.x.getSelectionOwner(p.dpy, p.atoms.clipboard)
	if owner == 0 {
		return "", false
	}
	if owner == p.helper && p.clip.owned {
		return p.clip.text, p.clip.hasText
	}
	s, ok, _ := p.readForeignText(p.atoms.utf8String, time.Now().Add(time.Second))
	return s, ok
}

func (p *plat) readForeignText(target uint64, deadline time.Time) (string, bool, error) {
	data, st := p.convertSelectionForMax(p.atoms.clipboard, target, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, deadline)
	if st == convRefused && target != xaString {
		target = xaString
		data, st = p.convertSelectionForMax(p.atoms.clipboard, target, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, deadline)
	}
	if st == convTooLarge {
		return "", false, platform.ErrDataTooLarge
	}
	if st != convOK {
		return "", false, nil
	}
	text, err := platform.DecodeClipboardTextBytes(data, target == xaString)
	return text, err == nil, err
}

// ReadClipboardData implements platform.Clipboard. Another owner is asked
// for TARGETS, then the requested formats, each with bounded waits.
func (p *plat) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	d, err := p.readClipboardData(want)
	p.Post(func() { done(d, err) })
}

func (p *plat) readClipboardData(want platform.ClipboardFormat) (platform.ClipboardData, error) {
	var d platform.ClipboardData
	owner := p.x.getSelectionOwner(p.dpy, p.atoms.clipboard)
	if owner == 0 {
		return d, nil
	}
	if owner == p.helper && p.clip.owned {
		if want&platform.ClipboardText != 0 && p.clip.hasText {
			d.Text = p.clip.text
			d.HasText = true
		}
		if want&platform.ClipboardHTML != 0 {
			d.HTML = p.clip.html
		}
		if want&platform.ClipboardURLs != 0 && len(p.clip.urls) > 0 {
			d.URLs = slices.Clone(p.clip.urls)
		}
		if want&platform.ClipboardFiles != 0 && len(p.clip.files) > 0 {
			d.Files = slices.Clone(p.clip.files)
		}
		if want&platform.ClipboardCustom != 0 && len(p.clip.custom) > 0 {
			d.Custom = platform.CloneCustomMap(p.clip.custom)
		}
		if img := p.clip.image; want&platform.ClipboardImage != 0 && img != nil {
			// Encoding does not need this thread.
			if png := img.PNG(); png != nil {
				d.ImageBytes, d.ImageType = png, "image/png"
			}
		}
		return d, nil
	}

	var info x11TargetInfo
	var hasTargets bool
	overallWait := 2500 * time.Millisecond
	if want&platform.ClipboardImage != 0 && imageReadWait > overallWait {
		overallWait = imageReadWait
	}
	overallDeadline := time.Now().Add(overallWait)
	if want&(platform.ClipboardImage|platform.ClipboardHTML|platform.ClipboardURLs|platform.ClipboardFiles|platform.ClipboardCustom) != 0 {
		data, typ, format, st := p.convertSelectionWithTypeForMax(p.atoms.clipboard, p.atoms.targets, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, overallDeadline)
		if st == convTooLarge {
			return d, platform.ErrDataTooLarge
		}
		if st == convOK && typ == xaAtom && format == 32 && len(data)%8 == 0 {
			info = p.analyzeTargets(atomList(data))
			hasTargets = true
		}
	}

	var err error
	if want&platform.ClipboardImage != 0 && hasTargets && info.imageTarget != 0 {
		data, st := p.convertSelectionForMax(p.atoms.clipboard, info.imageTarget, p.currentSelectionProp(), 0, platform.MaxClipboardImageBytes, overallDeadline)
		switch {
		case st == convTooLarge:
			return d, platform.ErrDataTooLarge
		case st == convOK && len(data) > 0:
			d.ImageBytes, d.ImageType = data, p.imageType(info.imageTarget)
		default:
			err = errImageNotProvided
		}
	}
	if want&platform.ClipboardText != 0 {
		target := p.atoms.utf8String
		if hasTargets {
			target = info.textTarget
		}
		if target != 0 {
			txt, hasText, txtErr := p.readForeignText(target, overallDeadline)
			if txtErr != nil {
				return d, txtErr
			}
			d.Text = txt
			d.HasText = hasText
		}
	}
	if want&platform.ClipboardHTML != 0 && hasTargets && info.htmlTarget != 0 {
		data, st := p.convertSelectionForMax(p.atoms.clipboard, info.htmlTarget, p.currentSelectionProp(), 0, platform.MaxClipboardHTMLBytes, overallDeadline)
		if st == convTooLarge {
			return d, platform.ErrDataTooLarge
		}
		if st == convOK && len(data) > 0 {
			html, decErr := platform.DecodeClipboardHTMLBytes(data)
			if decErr != nil {
				return d, decErr
			}
			d.HTML = html
		}
	}
	if want&(platform.ClipboardFiles|platform.ClipboardURLs) != 0 && hasTargets {
		if info.hasURIList {
			data, st := p.convertSelectionForMax(p.atoms.clipboard, p.atoms.xdnd.textURIList, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, overallDeadline)
			if st == convTooLarge {
				return d, platform.ErrDataTooLarge
			}
			if st == convOK && len(data) > 0 {
				files, urls, parseErr := platform.ParseURIList(data)
				if parseErr != nil {
					return d, parseErr
				}
				if want&platform.ClipboardFiles != 0 && len(files) > 0 {
					d.Files = files
				}
				if want&platform.ClipboardURLs != 0 && !info.hasGnome && len(urls) > 0 {
					d.URLs = urls
				}
			}
		}
		if want&platform.ClipboardFiles != 0 && len(d.Files) == 0 && info.hasGnome {
			data, st := p.convertSelectionForMax(p.atoms.clipboard, p.atoms.xdnd.gnomeCopiedFiles, p.currentSelectionProp(), 0, platform.MaxDataPackageBytes, overallDeadline)
			if st == convTooLarge {
				return d, platform.ErrDataTooLarge
			}
			if st == convOK && len(data) > 0 {
				files, _, parseErr := platform.ParseGnomeCopiedFiles(data)
				if parseErr != nil {
					return d, parseErr
				}
				if len(files) > 0 {
					d.Files = files
				}
			}
		}
	}
	if want&platform.ClipboardCustom != 0 && hasTargets && len(info.custom) > 0 {
		if len(info.custom) > platform.MaxCustomFormatsPerPackage {
			return d, platform.ErrDataTooLarge
		}
		totalCustom := 0
		for _, ct := range info.custom {
			remaining := platform.MaxDataPackageBytes - totalCustom
			data, st := p.convertSelectionForMax(p.atoms.clipboard, ct.atom, p.currentSelectionProp(), 0, remaining, overallDeadline)
			if st == convTooLarge {
				return d, platform.ErrDataTooLarge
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
	return d, err
}

func (p *plat) imageType(target uint64) string {
	switch target {
	case p.atoms.imagePNG:
		return "image/png"
	case p.atoms.imageBMP:
		return "image/bmp"
	}
	return "image/jpeg"
}

// atomList converts a format-32 property value, which Xlib returns as C
// longs, to atoms.
func atomList(b []byte) []uint64 {
	out := make([]uint64, len(b)/8)
	for i := range out {
		out[i] = binary.NativeEndian.Uint64(b[i*8:])
	}
	return out
}

type convStatus uint8

const (
	convOK convStatus = iota
	convRefused
	convTimeout
	convTooLarge
)

// convertSelection requests CLIPBOARD as target into p.helper and waits for
// the reply on this thread. Only selection traffic is consumed meanwhile;
// other events stay queued for the main loop.
func (p *plat) convertSelection(target uint64, deadline time.Time) ([]byte, convStatus) {
	a := &p.atoms
	return p.convertSelectionForMax(a.clipboard, target, p.currentSelectionProp(), 0, platform.MaxClipboardImageBytes, deadline)
}

func (p *plat) convertSelectionFor(selection, target, prop, timestamp uint64, deadline time.Time) ([]byte, convStatus) {
	return p.convertSelectionForMax(selection, target, prop, timestamp, platform.MaxClipboardImageBytes, deadline)
}

func (p *plat) convertSelectionForMax(selection, target, prop, timestamp uint64, maxBytes int, deadline time.Time) ([]byte, convStatus) {
	data, _, _, st := p.convertSelectionWithTypeForMax(selection, target, prop, timestamp, maxBytes, deadline)
	return data, st
}

func (p *plat) convertSelectionWithTypeForMax(selection, target, prop, timestamp uint64, maxBytes int, deadline time.Time) ([]byte, uint64, int32, convStatus) {
	if prop == 0 {
		prop = p.currentSelectionProp()
	}
	a := &p.atoms
	p.x.deleteProperty(p.dpy, p.helper, prop)
	p.x.convertSelection(p.dpy, selection, target, prop, p.helper, timestamp)
	p.x.flush(p.dpy)
	var ev xEvent
	for {
		p.serveQueuedRequests()
		if p.x.checkTypedWindowEvent(p.dpy, p.helper, evSelectionNotify, &ev) != 0 {
			n := eventAs[xSelectionEvent](&ev)
			if n.Selection != selection || n.Target != target || (n.Property != 0 && n.Property != prop) {
				continue // late reply to an earlier, timed-out or rotated request
			}
			if n.Property == 0 {
				return nil, 0, 0, convRefused
			}
			data, typ, format, ok, tooLarge := p.getPropertyLimitedWithFormat(p.helper, n.Property, true, maxBytes)
			switch {
			case !ok:
				return nil, 0, 0, convRefused
			case tooLarge:
				p.rotateSelectionProp()
				return nil, typ, format, convTooLarge
			case typ == a.incr:
				b, dataTyp, dataFmt, st := p.readIncremental(n.Property, maxBytes, deadline)
				if st == convTimeout || st == convTooLarge {
					p.rotateSelectionProp()
				}
				return b, dataTyp, dataFmt, st
			}
			return data, typ, format, convOK
		}
		if !p.waitConnection(deadline) {
			p.rotateSelectionProp()
			return nil, 0, 0, convTimeout
		}
	}
}

// readIncremental receives an INCR transfer: every new property value is a
// chunk, a zero-length value ends it. Wait deadlines advance per chunk up to
// overallDeadline and chunk reads never exempt typ == INCR from maxBytes.
func (p *plat) readIncremental(prop uint64, maxBytes int, overallDeadline time.Time) ([]byte, uint64, int32, convStatus) {
	acc := incrAccumulator{maxBytes: maxBytes}
	nextChunkDeadline := func() time.Time {
		step := time.Now().Add(time.Second)
		if step.Before(overallDeadline) {
			return step
		}
		return overallDeadline
	}
	waitDeadline := nextChunkDeadline()
	var dataTyp uint64
	var dataFormat int32
	var ev xEvent
	for {
		p.serveQueuedRequests()
		got := false
		for !got && p.x.checkTypedWindowEvent(p.dpy, p.helper, evPropertyNotify, &ev) != 0 {
			e := eventAs[xPropertyEvent](&ev)
			if got = e.Atom == prop && e.State == propertyNewVal; !got {
				p.incrEvent(e) // a transfer to ourselves
			}
		}
		if !got {
			if !p.waitConnection(waitDeadline) {
				return nil, 0, 0, convTimeout
			}
			continue
		}
		remaining := maxBytes - acc.total
		if maxBytes < 0 {
			remaining = -1
		}
		chunk, chunkTyp, chunkFmt, ok, tooLarge := p.getPropertyBounded(p.helper, prop, true, remaining, false)
		if !ok {
			continue // notification for a value already consumed
		}
		if tooLarge {
			return nil, 0, 0, convTooLarge
		}
		if dataTyp == 0 && chunkTyp != 0 {
			dataTyp, dataFormat = chunkTyp, chunkFmt
		}
		if len(chunk) == 0 {
			return acc.buf, dataTyp, dataFormat, convOK
		}
		if err := acc.push(chunk); err != nil {
			p.x.flush(p.dpy)
			return nil, 0, 0, convTooLarge
		}
		waitDeadline = nextChunkDeadline()
	}
}

// serveQueuedRequests answers selection requests and continues INCR
// transfers during nested waits and shutdown, forwarding unrelated
// PropertyNotify events to their owning handlers.
func (p *plat) serveQueuedRequests() {
	var ev xEvent
	for p.x.checkTypedEvent(p.dpy, evSelectionRequest, &ev) != 0 {
		p.serveSelection(eventAs[xSelectionRequestEvent](&ev))
	}
	var windows []uint64
	for _, s := range p.clipSends {
		// The helper's own property events belong to readIncremental.
		if s.requestor != p.helper && !slices.Contains(windows, s.requestor) {
			windows = append(windows, s.requestor)
		}
	}
	for _, w := range windows {
		for p.x.checkTypedWindowEvent(p.dpy, w, evPropertyNotify, &ev) != 0 {
			if p.incrEvent(eventAs[xPropertyEvent](&ev)) {
				continue
			}
			if !p.xsettingsEvent(&ev) {
				if win := p.windows[w]; win != nil {
					win.handle(&ev)
				}
			}
		}
	}
}

// serveSelection answers a SelectionRequest for CLIPBOARD.
func (p *plat) serveSelection(ev *xSelectionRequestEvent) {
	r := selRequest{requestor: ev.Requestor, selection: ev.Selection, target: ev.Target, property: ev.Property, time: ev.Time}
	if r.property == 0 {
		r.property = r.target // obsolete requestors
	}
	a, c := &p.atoms, &p.clip
	if ev.Window != p.helper || r.selection != a.clipboard || !c.owned {
		p.notifySelection(r, 0)
		return
	}
	switch {
	case r.target == a.targets:
		list := []uint64{a.targets}
		if c.hasText {
			list = append(list, a.utf8String, a.textPlainUTF8, a.text, xaString)
		}
		if c.html != "" && a.textHTML != 0 {
			list = append(list, a.textHTML)
			if a.textHTMLUTF8 != 0 {
				list = append(list, a.textHTMLUTF8)
			}
		}
		if c.image != nil {
			list = append(list, a.imagePNG)
		}
		if (len(c.files) > 0 || len(c.urls) > 0) && a.xdnd.textURIList != 0 {
			list = append(list, a.xdnd.textURIList)
		}
		if len(c.files) > 0 && a.xdnd.gnomeCopiedFiles != 0 {
			list = append(list, a.xdnd.gnomeCopiedFiles)
		}
		if len(c.customAtoms) > 0 {
			list = append(list, c.customAtoms...)
		}
		if c.sensitive {
			list = append(list, a.passwordHint)
		}
		p.x.changeProperty(p.dpy, r.requestor, r.property, xaAtom, 32, propModeReplace,
			(*byte)(unsafe.Pointer(&list[0])), int32(len(list)))
		p.notifySelection(r, r.property)
	case r.target == a.imagePNG && c.image != nil:
		p.clipWaits = append(p.clipWaits, clipWait{r, c.image})
		p.answerWaiting()
	case r.target == a.passwordHint && c.sensitive:
		// Klipper and fcitx5 skip content marked so (KeePassXC's convention).
		p.sendData(r, a.passwordHint, []byte("secret"))
	case c.hasText && (r.target == a.utf8String || r.target == a.textPlainUTF8):
		p.sendData(r, r.target, []byte(c.text))
	case c.hasText && r.target == a.text:
		p.sendData(r, a.utf8String, []byte(c.text))
	case c.hasText && r.target == xaString:
		p.sendData(r, xaString, utf8ToLatin1(c.text))
	case c.html != "" && ((r.target == a.textHTML && a.textHTML != 0) || (r.target == a.textHTMLUTF8 && a.textHTMLUTF8 != 0)):
		p.sendData(r, r.target, []byte(c.html))
	case (len(c.files) > 0 || len(c.urls) > 0) && r.target == a.xdnd.textURIList && a.xdnd.textURIList != 0:
		p.sendData(r, a.xdnd.textURIList, platform.FormatURIList(c.urls, c.files))
	case len(c.files) > 0 && r.target == a.xdnd.gnomeCopiedFiles && a.xdnd.gnomeCopiedFiles != 0:
		p.sendData(r, a.xdnd.gnomeCopiedFiles, platform.FormatGnomeCopiedFiles(c.files))
	default:
		if key, ok := c.customTargets[r.target]; ok {
			p.sendData(r, r.target, c.custom[key])
			return
		}
		p.notifySelection(r, 0)
	}
}

// answerWaiting answers the image requests whose image finished encoding.
func (p *plat) answerWaiting() {
	waits := p.clipWaits[:0]
	for _, w := range p.clipWaits {
		select {
		case <-w.image.Done():
			if png := w.image.PNG(); png != nil {
				p.sendData(w.req, p.atoms.imagePNG, png)
			} else {
				p.notifySelection(w.req, 0)
			}
		default:
			waits = append(waits, w)
		}
	}
	clear(p.clipWaits[len(waits):])
	p.clipWaits = waits
}

// sendData puts data of type typ in the requestor's property and notifies
// it; data larger than one request starts an INCR transfer.
func (p *plat) sendData(r selRequest, typ uint64, data []byte) {
	if len(data) <= p.maxPropBytes {
		p.x.changeProperty(p.dpy, r.requestor, r.property, typ, 8, propModeReplace, bytePtr(data), int32(len(data)))
		p.notifySelection(r, r.property)
		return
	}
	if i := p.incrIndex(r.requestor, r.property); i >= 0 {
		p.endIncr(i) // the requestor asked again
	}
	if p.foreignWindow(r.requestor) && r.requestor != p.xsettingsOwner {
		// Deleting the INCR property asks for the first chunk.
		p.x.selectInput(p.dpy, r.requestor, maskPropertyChange)
	}
	size := [1]int64{int64(len(data))}
	p.x.changeProperty(p.dpy, r.requestor, r.property, p.atoms.incr, 32, propModeReplace,
		(*byte)(unsafe.Pointer(&size[0])), 1)
	p.clipSends = append(p.clipSends, &incrSend{requestor: r.requestor, property: r.property, typ: typ,
		data: data, deadline: time.Now().Add(incrTimeout)})
	p.notifySelection(r, r.property)
}

func (p *plat) notifySelection(r selRequest, prop uint64) {
	var ev xEvent
	n := eventAs[xSelectionEvent](&ev)
	n.Type = evSelectionNotify
	n.Display = p.dpy
	n.Window = r.requestor
	n.Selection, n.Target, n.Property, n.Time = r.selection, r.target, prop, r.time
	p.x.sendEvent(p.dpy, r.requestor, 0, 0, &ev)
	p.x.flush(p.dpy)
}

// foreignWindow reports whether w is another client's window, whose events
// this client receives only while it selects them.
func (p *plat) foreignWindow(w uint64) bool { return w != p.helper && p.windows[w] == nil }

func (p *plat) incrIndex(requestor, property uint64) int {
	return slices.IndexFunc(p.clipSends, func(s *incrSend) bool {
		return s.requestor == requestor && s.property == property
	})
}

// incrEvent continues the INCR transfer a PropertyNotify belongs to and
// reports whether there is one.
func (p *plat) incrEvent(e *xPropertyEvent) bool {
	i := p.incrIndex(e.Window, e.Atom)
	if i < 0 {
		return false
	}
	if e.State != propertyDelete {
		return true // our own chunk arriving
	}
	s := p.clipSends[i]
	n := min(len(s.data), p.maxPropBytes, incrChunkMax)
	p.x.changeProperty(p.dpy, s.requestor, s.property, s.typ, 8, propModeReplace, bytePtr(s.data[:n]), int32(n))
	s.data = s.data[n:]
	s.deadline = time.Now().Add(incrTimeout)
	if n == 0 {
		p.endIncr(i)
	}
	p.x.flush(p.dpy)
	return true
}

func (p *plat) endIncr(i int) {
	s := p.clipSends[i]
	p.clipSends = slices.Delete(p.clipSends, i, i+1)
	if p.foreignWindow(s.requestor) && s.requestor != p.xsettingsOwner &&
		!slices.ContainsFunc(p.clipSends, func(o *incrSend) bool { return o.requestor == s.requestor }) {
		p.x.selectInput(p.dpy, s.requestor, 0)
	}
}

// expireIncr ends the INCR transfers whose requestor stopped reading and
// returns how long the loop may block until the next one expires (-1: no
// transfer).
func (p *plat) expireIncr(now time.Time) time.Duration {
	next := time.Duration(-1)
	for i := len(p.clipSends) - 1; i >= 0; i-- {
		d := p.clipSends[i].deadline.Sub(now)
		if d <= 0 {
			p.endIncr(i)
		} else if next < 0 || d < next {
			next = d
		}
	}
	return next
}

// finishClipboard answers the requests waiting for an image and completes
// the INCR transfers before the connection closes, for at most
// platform.ClipboardQuitWait; what remains is refused or dropped.
func (p *plat) finishClipboard() {
	skipNative := p.skipNativeCleanup() || p.x == nil || p.x.checkTypedEvent == nil
	if !skipNative && (p.clip.owned || len(p.clipWaits) > 0 || len(p.clipSends) > 0) {
		deadline := time.Now().Add(platform.ClipboardQuitWait)
		for {
			p.answerWaiting()
			p.serveQueuedRequests()
			p.expireIncr(time.Now())
			if (len(p.clipWaits) == 0 && len(p.clipSends) == 0) || !p.waitConnection(deadline) {
				break
			}
		}
		for _, w := range p.clipWaits {
			p.notifySelection(w.req, 0)
		}
		for len(p.clipSends) > 0 {
			p.endIncr(len(p.clipSends) - 1)
		}
	} else {
		p.clipSends = nil
	}
	for _, w := range p.clipWaits {
		if w.image != nil {
			w.image.Cancel()
		}
	}
	p.clipWaits = nil
	p.dropClipboard()
}
