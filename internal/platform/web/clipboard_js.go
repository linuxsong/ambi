//go:build js && wasm

package web

import (
	"math"
	"syscall/js"

	"github.com/linuxsong/ambi/internal/platform"
)

// ClipboardFormats reports the formats held by this application's last
// confirmed clipboard write (0 when unowned or cleared).
//
// Web capability boundary (ADR-084 stage 2A-2a, D2927):
//   - Browsers do not notify tabs when external programs alter the clipboard
//     and do not permit popup-free synchronous format probing.
//   - Ownership tracks only writes confirmed by the main thread and not yet
//     cleared or torn down; focus changes do not revoke confirmed ownership.
//   - Writes carrying URLs or Files fail synchronously with ErrUnsupported.
//   - Unready PendingImage values use Plan D: Go waits off the UI thread and
//     submits a single combined write if neither replaced nor blurred.
//   - Images read or pasted accept only image/png, image/jpeg, image/bmp, and
//     image/tiff; Sensitive is a best-effort hint.
//   - Teardown cancels pending images immediately without waiting for
//     ClipboardQuitWait and settles unresolved reads with ErrCanceled.
func (p *Platform) ClipboardFormats() platform.ClipboardFormat {
	if p == nil {
		return 0
	}
	return p.clip.formats()
}

// OwnsClipboard reports whether this application still holds the last
// confirmed clipboard write without reading clipboard contents.
func (p *Platform) OwnsClipboard() bool {
	if p == nil {
		return false
	}
	return p.clip.ownsClipboard()
}

// ReadClipboard returns text from the last confirmed in-app write without
// triggering a browser permission prompt.
func (p *Platform) ReadClipboard() (string, bool) {
	if p == nil {
		return "", false
	}
	return p.clip.readConfirmedText()
}

// WriteClipboard queues a plain-text clipboard write, ignoring errors.
func (p *Platform) WriteClipboard(text string) {
	_ = p.WriteClipboardText(text)
}

// WriteClipboardText validates runtime state and queues a single text
// representation (including empty text) on the lossless main-thread FIFO.
func (p *Platform) WriteClipboardText(text string) error {
	return p.writeClipboard(platform.ClipboardData{Text: text}, true)
}

// SetClipboardWriteHandler implements platform.AsyncClipboard.
func (p *Platform) SetClipboardWriteHandler(fn func(platform.ClipboardWriteResult)) {
	if p == nil {
		return
	}
	p.clip.writeHandler = fn
}

// WriteClipboardData validates d synchronously (rejecting URLs/Files with
// ErrUnsupported and oversized payloads with ErrDataTooLarge) and queues a
// single combined write on the lossless main-thread FIFO.
func (p *Platform) WriteClipboardData(d platform.ClipboardData) error {
	return p.writeClipboard(d, d.HasText || d.Text != "")
}

func (p *Platform) isRunning() bool {
	return p != nil && p.state.Load() == platRunning && !p.quitRequested.Load()
}

func (p *Platform) writeClipboard(d platform.ClipboardData, hasText bool) error {
	if !p.isRunning() {
		return platform.ErrUnavailable
	}
	disp, err := p.clip.prepareWrite(d, hasText)
	if err != nil {
		return err
	}
	if disp.sendNow {
		p.sendClipboardWrite(disp.gen, disp.snap)
		return nil
	}
	if disp.waitImg != nil {
		p.startPendingImageWait(disp.gen, disp.waitImg)
	}
	return nil
}

// ClearClipboard queues an asynchronous clipboard clear on the lossless FIFO.
func (p *Platform) ClearClipboard() error {
	if !p.isRunning() {
		return platform.ErrUnavailable
	}
	gen, err := p.clip.prepareClear()
	if err != nil {
		return err
	}
	p.callHostSafe("clearClipboard", float64(gen))
	return nil
}

// ReadClipboardData reads the requested formats from the browser clipboard via
// the main thread (deferring behind an active Plan D staging write).
func (p *Platform) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	if done == nil || p == nil {
		return
	}
	if !p.isRunning() {
		switch p.state.Load() {
		case platIdle:
			p.clip.enqueuePendingDelivery(clipPendingDelivery{done: done, err: platform.ErrUnavailable})
			p.schedulePendingClipDrain()
		case platRunning:
			// quitRequested is already true; beginTeardown will settle this
			// entry exactly once with ErrCanceled without posting a closure
			// that clearQueues would drop.
			p.clip.enqueuePendingDelivery(clipPendingDelivery{done: done, err: platform.ErrCanceled})
		default:
			// platClosing or platClosed: ignore silently without enqueuing or posting.
		}
		return
	}
	disp := p.clip.prepareRead(want, done)
	if disp.scheduleDelivery {
		p.schedulePendingClipDrain()
		return
	}
	if disp.deferred {
		return
	}
	p.callHostSafe("readClipboard", float64(disp.id), float64(disp.want))
}

func (p *Platform) startPendingImageWait(gen uint64, img platform.PendingImage) {
	quitCh := p.clip.ensureQuitCh()
	go func() {
		select {
		case <-img.Done():
			png := img.PNG()
			p.Post(func() {
				if !p.isRunning() {
					return
				}
				p.applyEncodeSettlement(p.clip.settleStagingEncode(gen, png))
			})
		case <-quitCh:
		}
	}()
}

func (p *Platform) schedulePendingClipDrain() {
	if p.clip.pendingDrainScheduled {
		return
	}
	p.clip.pendingDrainScheduled = true
	p.Post(p.runScheduledClipDrain)
}

func (p *Platform) runScheduledClipDrain() {
	p.clip.pendingDrainScheduled = false
	p.drainPendingClipDeliveriesBatch()
}

func (p *Platform) drainPendingClipDeliveriesBatch() {
	n := len(p.clip.pendingDeliveries)
	for range n {
		d, ok := p.clip.popPendingDelivery()
		if !ok {
			break
		}
		data, err := materializeDelivery(d, p.quitRequested.Load())
		d.done(data, err)
	}
	if len(p.clip.pendingDeliveries) > 0 && p.isRunning() {
		p.schedulePendingClipDrain()
	}
}

func (p *Platform) notifyClipWriteResult(res platform.ClipboardWriteResult) {
	if !p.isRunning() || p.clip.writeHandler == nil {
		return
	}
	fn := p.clip.writeHandler
	fn(res)
}

func (p *Platform) handleClipFocusLost() {
	reads, abortedStaging := p.clip.onFocusLost()
	p.sendReadDispatches(reads)
	if abortedStaging {
		p.notifyClipWriteResult(platform.ClipboardWriteResult{
			Kind: platform.ClipboardWriteSet,
			Err:  platform.ErrUnavailable,
		})
	}
}

func (p *Platform) applyEncodeSettlement(s clipEncodeSettlement) {
	if s.sendWrite {
		p.sendClipboardWrite(s.writeGen, s.writeSnap)
	}
	p.sendReadDispatches(s.releaseReads)
	if s.writeErr != nil {
		p.notifyClipWriteResult(platform.ClipboardWriteResult{
			Kind: platform.ClipboardWriteSet,
			Err:  s.writeErr,
		})
	}
	if s.scheduleDelivery {
		p.drainPendingClipDeliveriesBatch()
	}
}

func (p *Platform) sendReadDispatches(reads []clipReadDispatch) {
	for _, r := range reads {
		p.callHostSafe("readClipboard", float64(r.id), float64(r.want))
	}
}

func (p *Platform) bytesToJSUint8(src []byte) any {
	if len(src) == 0 || p.u8Ctor.Type() != js.TypeFunction {
		return nil
	}
	u8 := p.u8Ctor.New(len(src))
	js.CopyBytesToJS(u8, src)
	return u8
}

func (p *Platform) sendClipboardWrite(gen uint64, snap webClipSnapshot) {
	payload := js.Global().Get("Object").New()
	payload.Set("hasText", snap.hasText)
	payload.Set("text", snap.text)
	payload.Set("html", snap.html)
	if len(snap.pngBytes) > 0 {
		payload.Set("pngBytes", p.bytesToJSUint8(snap.pngBytes))
	} else {
		payload.Set("pngBytes", js.Null())
	}
	entries := js.Global().Get("Array").New()
	if len(snap.custom) > 0 {
		for k, v := range snap.custom {
			item := js.Global().Get("Object").New()
			item.Set("mime", k)
			item.Set("bytes", p.bytesToJSUint8(v))
			entries.Call("push", item)
		}
	}
	payload.Set("customEntries", entries)
	p.callHostSafe("writeClipboard", float64(gen), payload)
}

func parseSafeJSUint(v js.Value, minVal uint64) (uint64, bool) {
	if v.Type() != js.TypeNumber {
		return 0, false
	}
	n := v.Float()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < float64(minVal) || n > float64(maxSafeJSInt) {
		return 0, false
	}
	return uint64(n), true
}

func parseJSStringOpt(v js.Value, maxBytes int) (string, bool) {
	if v.Type() == js.TypeUndefined || v.IsNull() {
		return "", true
	}
	if v.Type() != js.TypeString {
		return "", false
	}
	s := v.String()
	if len(s) > maxBytes {
		return "", false
	}
	return s, true
}

func (p *Platform) parseJSBytesOpt(v js.Value, maxBytes int) ([]byte, bool) {
	if v.Type() == js.TypeUndefined || v.IsNull() {
		return nil, true
	}
	if !isHostObject(v) || !p.isUint8View(v) {
		return nil, false
	}
	blVal := v.Get("byteLength")
	if blVal.Type() != js.TypeNumber {
		return nil, false
	}
	bl := blVal.Float()
	if math.IsNaN(bl) || math.IsInf(bl, 0) || math.Trunc(bl) != bl || bl < 0 || bl > float64(maxBytes) {
		return nil, false
	}
	n := int(bl)
	if n == 0 {
		return nil, true
	}
	buf := make([]byte, n)
	if copied := js.CopyBytesToGo(buf, v); copied != n {
		return nil, false
	}
	return buf, true
}

func (p *Platform) parseJSCustomEntries(v js.Value) (map[string][]byte, int, bool) {
	if v.Type() == js.TypeUndefined || v.IsNull() {
		return nil, 0, true
	}
	if !isHostObject(v) {
		return nil, 0, false
	}
	lenVal := v.Get("length")
	if lenVal.Type() != js.TypeNumber {
		return nil, 0, false
	}
	rawLen := lenVal.Float()
	if math.IsNaN(rawLen) || math.IsInf(rawLen, 0) || math.Trunc(rawLen) != rawLen || rawLen < 0 || rawLen > platform.MaxCustomFormatsPerPackage {
		return nil, 0, false
	}
	count := int(rawLen)
	if count == 0 {
		return nil, 0, true
	}
	out := make(map[string][]byte, count)
	total := 0
	for i := range count {
		entry := v.Index(i)
		if !isHostObject(entry) {
			return nil, 0, false
		}
		mime, ok := parseJSStringOpt(entry.Get("mime"), platform.MaxCustomFormatKeyBytes)
		if !ok {
			return nil, 0, false
		}
		// Skip reserved keys written by external web pages without dropping
		// valid sibling formats (matching desktop clipboard backends).
		if platform.ValidateCustomKey(mime) != nil {
			continue
		}
		data, ok := p.parseJSBytesOpt(entry.Get("bytes"), platform.MaxDataPackageBytes)
		if !ok || total > platform.MaxDataPackageBytes-len(data) {
			return nil, 0, false
		}
		total += len(data)
		out[mime] = data
	}
	if len(out) == 0 {
		return nil, 0, true
	}
	return out, total, true
}

func parseJSURLList(v js.Value) ([]string, int, bool) {
	if v.Type() == js.TypeUndefined || v.IsNull() {
		return nil, 0, true
	}
	if !isHostObject(v) {
		return nil, 0, false
	}
	lenVal := v.Get("length")
	if lenVal.Type() != js.TypeNumber {
		return nil, 0, false
	}
	rawLen := lenVal.Float()
	if math.IsNaN(rawLen) || math.IsInf(rawLen, 0) || math.Trunc(rawLen) != rawLen || rawLen < 0 || rawLen > 1024 {
		return nil, 0, false
	}
	count := int(rawLen)
	if count == 0 {
		return nil, 0, true
	}
	out := make([]string, 0, count)
	total := 0
	for i := range count {
		s, ok := parseJSStringOpt(v.Index(i), platform.MaxDataPackageBytes)
		if !ok || total > platform.MaxDataPackageBytes-len(s) {
			return nil, 0, false
		}
		if s == "" {
			continue
		}
		total += len(s)
		out = append(out, s)
	}
	return out, total, true
}

func (p *Platform) handleJSClipboard(args []js.Value) any {
	if p.state.Load() != platRunning || p.quitRequested.Load() {
		return nil
	}
	if len(args) < 1 || !isHostObject(args[0]) {
		return nil
	}
	msg := args[0]
	kindVal := msg.Get("type")
	if kindVal.Type() != js.TypeString {
		return nil
	}
	switch kindVal.String() {
	case "paste":
		p.enqueueJSPaste(msg)
	case "clipboardWriteResult":
		p.enqueueJSWriteResult(msg)
	case "clipboardReadResult":
		p.enqueueJSReadResult(msg)
	default:
	}
	return nil
}

func parseJSOptionalBool(v js.Value) (bool, bool) {
	if v.Type() == js.TypeUndefined {
		return false, true
	}
	if v.Type() != js.TypeBoolean {
		return false, false
	}
	return v.Bool(), true
}

func clampClipErrCode(code uint64) uint8 {
	if code <= 255 {
		return uint8(code)
	}
	return ClipErrUnavailable
}

func (p *Platform) enqueueJSPaste(msg js.Value) {
	if _, ok := parseSafeJSUint(msg.Get("seq"), 1); !ok {
		return
	}
	sessionGen, ok := parseSafeJSUint(msg.Get("sessionGen"), 0)
	if !ok {
		return
	}
	policyGen, ok := parseSafeJSUint(msg.Get("policyGen"), 0)
	if !ok {
		return
	}
	asyncVal := msg.Get("async")
	if asyncVal.Type() != js.TypeBoolean {
		return
	}
	hasTextProp, ok := parseJSOptionalBool(msg.Get("hasText"))
	if !ok {
		return
	}
	text, ok := parseJSStringOpt(msg.Get("text"), platform.MaxDataPackageBytes)
	if !ok {
		return
	}
	html, ok := parseJSStringOpt(msg.Get("html"), platform.MaxDataPackageBytes)
	if !ok {
		return
	}
	urls, urlBytes, ok := parseJSURLList(msg.Get("urls"))
	if !ok {
		return
	}
	imgType, ok := parseJSStringOpt(msg.Get("imageType"), 64)
	if !ok {
		return
	}
	imgBytes, ok := p.parseJSBytesOpt(msg.Get("imageBytes"), platform.MaxClipboardImageBytes)
	if !ok {
		return
	}
	if len(imgBytes) > 0 && !isAllowedImageMIME(imgType) {
		return
	}
	hasText := hasTextProp || text != ""
	estBytes := len(text) + len(html) + urlBytes + len(imgBytes)
	if estBytes == 0 && hasText {
		estBytes = clipPlaceholderEstBytes
	}
	if estBytes <= 0 {
		return
	}
	pasteMsg := webPasteMsg{
		sessionGen: sessionGen,
		policyGen:  policyGen,
		async:      asyncVal.Bool(),
		hasText:    hasText,
		text:       text,
		html:       html,
		urls:       urls,
		imageType:  imgType,
		imageBytes: imgBytes,
	}

	p.mu.Lock()
	enqueued := false
	if p.state.Load() == platRunning && !p.quitRequested.Load() && p.clip.canEnqueuePasteLocked(estBytes) {
		p.inQueue = append(p.inQueue, inboundItem{kind: inboundPaste, paste: pasteMsg, estBytes: estBytes})
		p.clip.notePasteEnqueuedLocked(estBytes)
		enqueued = true
	}
	p.mu.Unlock()
	if enqueued {
		p.signalWakeup()
	}
}

func (p *Platform) enqueueJSWriteResult(msg js.Value) {
	writeGen, ok := parseSafeJSUint(msg.Get("writeGen"), 1)
	if !ok {
		return
	}
	res := webClipResult{
		kind:     clipResWrite,
		writeGen: writeGen,
		estBytes: clipPlaceholderEstBytes,
	}
	okVal := msg.Get("ok")
	if okVal.Type() == js.TypeBoolean {
		res.ok = okVal.Bool()
		if mask, maskOK := parseSafeJSUint(msg.Get("writtenMask"), 0); maskOK {
			res.writtenMask = platform.ClipboardFormat(mask) & webWriteFormatsMask
			if code, codeOK := parseSafeJSUint(msg.Get("errCode"), 0); codeOK {
				res.errCode = clampClipErrCode(code)
			}
		} else {
			res.ok = false
			res.errCode = ClipErrUnavailable
		}
		if !res.ok && res.errCode == ClipErrNone {
			res.errCode = ClipErrUnavailable
		}
	} else {
		res.ok = false
		res.errCode = ClipErrUnavailable
	}

	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() {
		p.clip.pushClipResultLocked(res)
	}
	p.mu.Unlock()
	p.signalWakeup()
}

func (p *Platform) enqueueJSReadResult(msg js.Value) {
	reqID, ok := parseSafeJSUint(msg.Get("reqID"), 1)
	if !ok {
		return
	}
	fallback := func(code uint8) webClipResult {
		return webClipResult{
			kind:        clipResRead,
			reqID:       reqID,
			errCode:     code,
			estBytes:    clipPlaceholderEstBytes,
			placeholder: true,
		}
	}
	errCodeVal, ok := parseSafeJSUint(msg.Get("errCode"), 0)
	if !ok {
		p.enqueueClipResult(fallback(ClipErrUnavailable))
		return
	}
	if errCodeVal != uint64(ClipErrNone) {
		p.enqueueClipResult(webClipResult{
			kind:     clipResRead,
			reqID:    reqID,
			errCode:  clampClipErrCode(errCodeVal),
			estBytes: clipPlaceholderEstBytes,
		})
		return
	}
	hasTextProp, ok := parseJSOptionalBool(msg.Get("hasText"))
	if !ok {
		p.enqueueClipResult(fallback(ClipErrUnavailable))
		return
	}
	text, ok := parseJSStringOpt(msg.Get("text"), platform.MaxDataPackageBytes)
	if !ok {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	html, ok := parseJSStringOpt(msg.Get("html"), platform.MaxDataPackageBytes)
	if !ok {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	imgType, ok := parseJSStringOpt(msg.Get("imageType"), 64)
	if !ok {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	imgBytes, ok := p.parseJSBytesOpt(msg.Get("imageBytes"), platform.MaxClipboardImageBytes)
	if !ok {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	if len(imgBytes) > 0 && !isAllowedImageMIME(imgType) {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	custom, customBytes, ok := p.parseJSCustomEntries(msg.Get("customEntries"))
	if !ok {
		p.enqueueClipResult(fallback(ClipErrDataTooLarge))
		return
	}
	estBytes := max(len(text)+len(html)+len(imgBytes)+customBytes, clipPlaceholderEstBytes)
	p.enqueueClipResult(webClipResult{
		kind:       clipResRead,
		reqID:      reqID,
		errCode:    ClipErrNone,
		hasText:    hasTextProp || text != "",
		text:       text,
		html:       html,
		imageType:  imgType,
		imageBytes: imgBytes,
		custom:     custom,
		estBytes:   estBytes,
	})
}

func (p *Platform) enqueueClipResult(res webClipResult) {
	p.mu.Lock()
	if p.state.Load() == platRunning && !p.quitRequested.Load() {
		p.clip.pushClipResultLocked(res)
	}
	p.mu.Unlock()
	p.signalWakeup()
}

func (p *Platform) applyClipResult(res webClipResult) {
	resolvedRead, okRead, resolvedWrite, okWrite := p.clip.applyResult(res)
	if okRead && resolvedRead.done != nil {
		resolvedRead.done(resolvedRead.data, resolvedRead.err)
	}
	if okWrite {
		p.notifyClipWriteResult(resolvedWrite.result)
	}
}
