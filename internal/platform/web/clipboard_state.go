package web

import (
	"slices"
	"sync"

	"github.com/linuxsong/ambi/internal/platform"
)

// Shared Web clipboard error codes mirrored in js/host.mjs and js/worker.mjs.
const (
	ClipErrNone         uint8 = 0
	ClipErrUnavailable  uint8 = 1
	ClipErrDataTooLarge uint8 = 2
	ClipErrUnsupported  uint8 = 3
)

const (
	maxClipInFlight         = 32
	maxClipReads            = 64
	maxClipResultQueue      = 64
	maxClipResultQueueBytes = 112 << 20
	maxClipResultBurst      = 4
	maxClipPlaceholderExtra = maxClipInFlight + maxClipReads
	maxPasteQueueCount      = 4
	maxPasteQueueBytes      = 112 << 20
	clipPlaceholderEstBytes = 64

	webWriteFormatsMask = platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage | platform.ClipboardCustom
	webReadFormatsMask  = platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage | platform.ClipboardCustom
)

type clipOwnershipState uint8

const (
	clipUnowned clipOwnershipState = iota
	clipOwned
)

type clipOpKind uint8

const (
	clipOpWrite clipOpKind = iota + 1
	clipOpClear
)

type webClipResultKind uint8

const (
	clipResWrite webClipResultKind = iota + 1
	clipResRead
)

type webClipSnapshot struct {
	hasText   bool
	text      string
	html      string
	pngBytes  []byte
	custom    map[string][]byte
	sensitive bool
	formats   platform.ClipboardFormat
}

func computeSnapshotFormats(s *webClipSnapshot) platform.ClipboardFormat {
	var f platform.ClipboardFormat
	if s.hasText {
		f |= platform.ClipboardText
	}
	if s.html != "" {
		f |= platform.ClipboardHTML
	}
	if len(s.pngBytes) > 0 {
		f |= platform.ClipboardImage
	}
	if len(s.custom) > 0 {
		f |= platform.ClipboardCustom
	}
	return f
}

func cloneClipSnapshot(d platform.ClipboardData, hasText bool) webClipSnapshot {
	snap := webClipSnapshot{
		hasText:   hasText,
		text:      d.Text,
		html:      d.HTML,
		custom:    platform.CloneCustomMap(d.Custom),
		sensitive: d.Sensitive,
	}
	snap.formats = computeSnapshotFormats(&snap)
	return snap
}

func (s *webClipSnapshot) hasNonImageContent() bool {
	return s.hasText || s.html != "" || len(s.custom) > 0
}

func (s *webClipSnapshot) toClipboardData(want platform.ClipboardFormat, png []byte) platform.ClipboardData {
	var out platform.ClipboardData
	if want&platform.ClipboardText != 0 && s.hasText {
		out.Text = s.text
		out.HasText = true
	}
	if want&platform.ClipboardHTML != 0 && s.html != "" {
		out.HTML = s.html
	}
	if want&platform.ClipboardImage != 0 && len(png) > 0 && len(png) <= platform.MaxClipboardImageBytes {
		out.ImageBytes = slices.Clone(png)
		out.ImageType = "image/png"
	}
	if want&platform.ClipboardCustom != 0 && len(s.custom) > 0 {
		out.Custom = platform.CloneCustomMap(s.custom)
	}
	out.Sensitive = s.sensitive
	return out
}

type clipPendingOp struct {
	gen  uint64
	kind clipOpKind
	snap *webClipSnapshot
}

type clipReadReq struct {
	id   uint64
	want platform.ClipboardFormat
	done func(platform.ClipboardData, error)
}

type webStagingWrite struct {
	gen           uint64
	img           platform.PendingImage
	snap          webClipSnapshot
	deferredReads []clipReadReq
	settled       bool
}

type webRetiredEncode struct {
	gen           uint64
	img           platform.PendingImage
	snap          webClipSnapshot
	deferredReads []clipReadReq
	settled       bool
}

type webClipResult struct {
	kind        webClipResultKind
	writeGen    uint64
	ok          bool
	writtenMask platform.ClipboardFormat
	reqID       uint64
	errCode     uint8
	hasText     bool
	text        string
	html        string
	imageType   string
	imageBytes  []byte
	custom      map[string][]byte
	estBytes    int
	placeholder bool
}

type webPasteMsg struct {
	sessionGen uint64
	policyGen  uint64
	async      bool
	hasText    bool
	text       string
	html       string
	urls       []string
	imageType  string
	imageBytes []byte
}

type clipWriteDispatch struct {
	sendNow bool
	gen     uint64
	snap    webClipSnapshot
	waitImg platform.PendingImage
}

type clipReadDispatch struct {
	deferred         bool
	scheduleDelivery bool
	id               uint64
	want             platform.ClipboardFormat
}

type clipEncodeSettlement struct {
	sendWrite        bool
	writeGen         uint64
	writeSnap        webClipSnapshot
	writeErr         error
	releaseReads     []clipReadDispatch
	scheduleDelivery bool
}

type resolvedClipRead struct {
	done func(platform.ClipboardData, error)
	data platform.ClipboardData
	err  error
}

type resolvedClipWrite struct {
	result platform.ClipboardWriteResult
}

// clipPendingDelivery holds one settled read awaiting lazy UI-thread delivery.
// sharedSnap and sharedPNG are read-only shared references cloned one callback
// at a time inside materializeDelivery to avoid O(N * 64 MiB) spikes.
type clipPendingDelivery struct {
	done       func(platform.ClipboardData, error)
	want       platform.ClipboardFormat
	err        error
	sharedSnap *webClipSnapshot
	sharedPNG  []byte
}

// webClipboardState owns the Web clipboard authority, lossless in-flight FIFO,
// Plan D PendingImage staging/retired slots, async read registry, lazy
// pendingDeliveries ledger, and bounded result/paste queue accounting
// (SSOT rows 3, 4, 5, 6).
//
// Fields under "mu-protected" require the owning Platform.mu; all other fields
// are UI-thread only.
type webClipboardState struct {
	ownership    clipOwnershipState
	confirmed    *webClipSnapshot
	inFlight     []clipPendingOp
	nextWriteGen uint64
	focusEpoch   uint64

	staging      *webStagingWrite
	retired      []*webRetiredEncode
	writeHandler func(platform.ClipboardWriteResult)

	quitCh   chan struct{}
	quitOnce sync.Once

	readReqs              map[uint64]clipReadReq
	pendingDeliveries     []clipPendingDelivery
	pendingDrainScheduled bool
	nextReadID            uint64

	// Protected by Platform.mu.
	clipResults           []webClipResult
	normalClipResultCount int
	clipResultBytes       int
	clipResultBurst       int
	pasteQueueCount       int
	pasteQueueBytes       int
}

func newWebClipboardState() webClipboardState {
	return webClipboardState{
		quitCh: make(chan struct{}),
	}
}

func (s *webClipboardState) ensureQuitCh() <-chan struct{} {
	if s.quitCh == nil {
		s.quitCh = make(chan struct{})
	}
	return s.quitCh
}

func (s *webClipboardState) ownsClipboard() bool {
	return s.ownership == clipOwned
}

func (s *webClipboardState) formats() platform.ClipboardFormat {
	if s.ownership != clipOwned || s.confirmed == nil {
		return 0
	}
	return s.confirmed.formats
}

func (s *webClipboardState) readConfirmedText() (string, bool) {
	if s.ownership != clipOwned || s.confirmed == nil || !s.confirmed.hasText {
		return "", false
	}
	return s.confirmed.text, true
}

func (s *webClipboardState) hasImageRef(img platform.PendingImage) bool {
	if img == nil {
		return false
	}
	if s.staging != nil && s.staging.img == img {
		return true
	}
	for _, r := range s.retired {
		if r.img == img {
			return true
		}
	}
	return false
}

func (s *webClipboardState) cancelImageIfUnreferenced(img platform.PendingImage) {
	if img != nil && !s.hasImageRef(img) {
		img.Cancel()
	}
}

func (s *webClipboardState) allocWriteGen() (uint64, bool) {
	if s.nextWriteGen >= maxSafeJSInt {
		return 0, false
	}
	s.nextWriteGen++
	return s.nextWriteGen, true
}

func (s *webClipboardState) allocReadID() (uint64, bool) {
	if s.nextReadID >= maxSafeJSInt {
		return 0, false
	}
	s.nextReadID++
	return s.nextReadID, true
}

func (s *webClipboardState) totalPendingReads() int {
	total := len(s.readReqs)
	if s.staging != nil {
		total += len(s.staging.deferredReads)
	}
	for _, r := range s.retired {
		total += len(r.deferredReads)
	}
	return total
}

func (s *webClipboardState) retireOrDropStaging() platform.PendingImage {
	old := s.staging
	s.staging = nil
	if old == nil || old.settled {
		return nil
	}
	if len(old.deferredReads) > 0 {
		s.retired = append(s.retired, &webRetiredEncode{
			gen:           old.gen,
			img:           old.img,
			snap:          old.snap,
			deferredReads: old.deferredReads,
		})
		old.deferredReads = nil
		return nil
	}
	old.settled = true
	return old.img
}

func (s *webClipboardState) checkWriteCapacity() error {
	if s.nextWriteGen >= maxSafeJSInt {
		return platform.ErrUnavailable
	}
	used := len(s.inFlight)
	if s.staging != nil {
		used++
	}
	if used >= maxClipInFlight {
		return platform.ErrUnavailable
	}
	return nil
}

func (s *webClipboardState) prepareWrite(d platform.ClipboardData, hasText bool) (clipWriteDispatch, error) {
	if len(d.URLs) > 0 || len(d.Files) > 0 {
		return clipWriteDispatch{}, platform.ErrUnsupported
	}
	if err := platform.ValidateClipboardData(d); err != nil {
		return clipWriteDispatch{}, err
	}
	if err := s.checkWriteCapacity(); err != nil {
		return clipWriteDispatch{}, err
	}

	snap := cloneClipSnapshot(d, hasText)
	if d.Image == nil {
		oldImg := s.retireOrDropStaging()
		s.cancelImageIfUnreferenced(oldImg)
		return s.commitSyncWrite(snap), nil
	}

	select {
	case <-d.Image.Done():
		png := d.Image.PNG()
		if len(png) > platform.MaxClipboardImageBytes {
			if !snap.hasNonImageContent() {
				return clipWriteDispatch{}, platform.ErrDataTooLarge
			}
			png = nil
		}
		if len(png) == 0 && !snap.hasNonImageContent() {
			// Pure canceled/empty ready image: fail synchronously so AsyncClipboard
			// callers never wait for a receipt that will never be dispatched.
			return clipWriteDispatch{}, platform.ErrUnavailable
		}
		oldImg := s.retireOrDropStaging()
		s.cancelImageIfUnreferenced(oldImg)
		if len(png) > 0 {
			snap.pngBytes = slices.Clone(png)
			snap.formats = computeSnapshotFormats(&snap)
		}
		return s.commitSyncWrite(snap), nil
	default:
	}

	// Unready PendingImage (Plan D): reserve a single inFlight seat in staging
	// and wait off the UI thread before submitting one combined write.
	gen, ok := s.allocWriteGen()
	if !ok {
		return clipWriteDispatch{}, platform.ErrUnavailable
	}
	oldImg := s.retireOrDropStaging()
	s.staging = &webStagingWrite{
		gen:  gen,
		img:  d.Image,
		snap: snap,
	}
	// Cancel oldImg only after installing the new staging slot so reusing the
	// same PendingImage instance never self-cancels.
	s.cancelImageIfUnreferenced(oldImg)
	return clipWriteDispatch{gen: gen, waitImg: d.Image}, nil
}

func (s *webClipboardState) commitSyncWrite(snap webClipSnapshot) clipWriteDispatch {
	gen, _ := s.allocWriteGen()
	copied := snap
	s.inFlight = append(s.inFlight, clipPendingOp{
		gen:  gen,
		kind: clipOpWrite,
		snap: &copied,
	})
	return clipWriteDispatch{sendNow: true, gen: gen, snap: snap}
}

func (s *webClipboardState) prepareClear() (uint64, error) {
	if err := s.checkWriteCapacity(); err != nil {
		return 0, err
	}
	oldImg := s.retireOrDropStaging()
	s.cancelImageIfUnreferenced(oldImg)
	gen, _ := s.allocWriteGen()
	s.inFlight = append(s.inFlight, clipPendingOp{
		gen:  gen,
		kind: clipOpClear,
	})
	return gen, nil
}

// onFocusLost advances focusEpoch, cancels any active staging write, and
// releases its deferred reads directly to the main thread without altering
// confirmed ownership.
func (s *webClipboardState) onFocusLost() ([]clipReadDispatch, bool) {
	s.focusEpoch++
	old := s.staging
	if old == nil {
		return nil, false
	}
	s.staging = nil
	old.settled = true
	deferred := old.deferredReads
	old.deferredReads = nil
	s.cancelImageIfUnreferenced(old.img)
	return s.promoteDeferredReads(deferred), true
}

func (s *webClipboardState) promoteDeferredReads(deferred []clipReadReq) []clipReadDispatch {
	if len(deferred) == 0 {
		return nil
	}
	if s.readReqs == nil {
		s.readReqs = make(map[uint64]clipReadReq, len(deferred))
	}
	out := make([]clipReadDispatch, 0, len(deferred))
	for _, req := range deferred {
		s.readReqs[req.id] = req
		out = append(out, clipReadDispatch{id: req.id, want: req.want})
	}
	return out
}

func clipErrorOrDefault(code uint8, fallback error) error {
	if err := clipErrorFromCode(code); err != nil {
		return err
	}
	return fallback
}

func (s *webClipboardState) settleWriteResult(gen uint64, ok bool, writtenMask platform.ClipboardFormat, errCode uint8) (resolvedClipWrite, bool) {
	idx := -1
	for i := range s.inFlight {
		if s.inFlight[i].gen == gen {
			idx = i
			break
		}
	}
	if idx < 0 {
		return resolvedClipWrite{}, false
	}
	op := s.inFlight[idx]
	s.inFlight = slices.Delete(s.inFlight, idx, idx+1)
	kind := platform.ClipboardWriteSet
	if op.kind == clipOpClear {
		kind = platform.ClipboardWriteClear
	}
	if !ok {
		return resolvedClipWrite{
			result: platform.ClipboardWriteResult{
				Kind: kind,
				Err:  clipErrorOrDefault(errCode, platform.ErrUnavailable),
			},
		}, true
	}
	if op.kind == clipOpClear {
		s.ownership = clipUnowned
		s.confirmed = nil
		return resolvedClipWrite{
			result: platform.ClipboardWriteResult{
				Kind: platform.ClipboardWriteClear,
			},
		}, true
	}
	snap := *op.snap
	snap.formats &= writtenMask
	if snap.formats == 0 {
		return resolvedClipWrite{
			result: platform.ClipboardWriteResult{
				Kind: platform.ClipboardWriteSet,
				Err:  clipErrorOrDefault(errCode, platform.ErrUnsupported),
			},
		}, true
	}
	if snap.formats&platform.ClipboardText == 0 {
		snap.hasText = false
		snap.text = ""
	}
	if snap.formats&platform.ClipboardHTML == 0 {
		snap.html = ""
	}
	if snap.formats&platform.ClipboardImage == 0 {
		snap.pngBytes = nil
	}
	if snap.formats&platform.ClipboardCustom == 0 {
		snap.custom = nil
	}
	s.ownership = clipOwned
	s.confirmed = &snap
	return resolvedClipWrite{
		result: platform.ClipboardWriteResult{
			Kind:    platform.ClipboardWriteSet,
			Formats: snap.formats,
		},
	}, true
}

func (s *webClipboardState) settleStagingEncode(gen uint64, png []byte) clipEncodeSettlement {
	if st := s.staging; st != nil && st.gen == gen {
		return s.settleActiveStaging(st, png)
	}
	for i, r := range s.retired {
		if r.gen == gen {
			s.retired = slices.Delete(s.retired, i, i+1)
			return s.settleRetiredEncode(r, png)
		}
	}
	return clipEncodeSettlement{}
}

func (s *webClipboardState) settleActiveStaging(st *webStagingWrite, png []byte) clipEncodeSettlement {
	if st.settled {
		return clipEncodeSettlement{}
	}
	st.settled = true
	s.staging = nil
	deferred := st.deferredReads
	st.deferredReads = nil

	var out clipEncodeSettlement
	hasImg := len(png) > 0 && len(png) <= platform.MaxClipboardImageBytes
	if hasImg {
		st.snap.pngBytes = slices.Clone(png)
		st.snap.formats = computeSnapshotFormats(&st.snap)
	}
	if hasImg || st.snap.hasNonImageContent() {
		copied := st.snap
		s.inFlight = append(s.inFlight, clipPendingOp{
			gen:  st.gen,
			kind: clipOpWrite,
			snap: &copied,
		})
		out.sendWrite = true
		out.writeGen = st.gen
		out.writeSnap = copied
	} else if len(png) > platform.MaxClipboardImageBytes {
		out.writeErr = platform.ErrDataTooLarge
	} else {
		out.writeErr = platform.ErrUnavailable
	}
	out.releaseReads = s.promoteDeferredReads(deferred)
	return out
}

func (s *webClipboardState) enqueuePendingDelivery(d clipPendingDelivery) {
	if d.done == nil {
		return
	}
	s.pendingDeliveries = append(s.pendingDeliveries, d)
}

func (s *webClipboardState) popPendingDelivery() (clipPendingDelivery, bool) {
	if len(s.pendingDeliveries) == 0 {
		return clipPendingDelivery{}, false
	}
	d := s.pendingDeliveries[0]
	s.pendingDeliveries[0] = clipPendingDelivery{}
	s.pendingDeliveries = s.pendingDeliveries[1:]
	if len(s.pendingDeliveries) == 0 {
		s.pendingDeliveries = nil
	}
	return d, true
}

func materializeDelivery(d clipPendingDelivery, quitting bool) (platform.ClipboardData, error) {
	if quitting {
		return platform.ClipboardData{}, platform.ErrCanceled
	}
	if d.err != nil {
		return platform.ClipboardData{}, d.err
	}
	if d.sharedSnap != nil {
		return d.sharedSnap.toClipboardData(d.want, d.sharedPNG), nil
	}
	return platform.ClipboardData{}, nil
}

func (s *webClipboardState) settleRetiredEncode(r *webRetiredEncode, png []byte) clipEncodeSettlement {
	if r.settled {
		return clipEncodeSettlement{}
	}
	r.settled = true
	deferred := r.deferredReads
	r.deferredReads = nil
	s.cancelImageIfUnreferenced(r.img)

	tooLarge := len(png) > platform.MaxClipboardImageBytes
	validPNG := png
	if tooLarge {
		validPNG = nil
	}
	snapCopy := r.snap
	for _, req := range deferred {
		if tooLarge && req.want&platform.ClipboardImage != 0 && !snapCopy.hasNonImageContent() {
			s.enqueuePendingDelivery(clipPendingDelivery{done: req.done, err: platform.ErrDataTooLarge})
			continue
		}
		s.enqueuePendingDelivery(clipPendingDelivery{
			done:       req.done,
			want:       req.want,
			sharedSnap: &snapCopy,
			sharedPNG:  validPNG,
		})
	}
	return clipEncodeSettlement{scheduleDelivery: len(deferred) > 0}
}

func (s *webClipboardState) prepareRead(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) clipReadDispatch {
	want &= webReadFormatsMask
	if want == 0 {
		s.enqueuePendingDelivery(clipPendingDelivery{done: done})
		return clipReadDispatch{scheduleDelivery: true}
	}
	if s.totalPendingReads() >= maxClipReads {
		s.enqueuePendingDelivery(clipPendingDelivery{done: done, err: platform.ErrUnavailable})
		return clipReadDispatch{scheduleDelivery: true}
	}
	id, ok := s.allocReadID()
	if !ok {
		s.enqueuePendingDelivery(clipPendingDelivery{done: done, err: platform.ErrUnavailable})
		return clipReadDispatch{scheduleDelivery: true}
	}
	req := clipReadReq{id: id, want: want, done: done}
	if s.staging != nil {
		s.staging.deferredReads = append(s.staging.deferredReads, req)
		return clipReadDispatch{deferred: true, id: id, want: want}
	}
	if s.readReqs == nil {
		s.readReqs = make(map[uint64]clipReadReq)
	}
	s.readReqs[id] = req
	return clipReadDispatch{id: id, want: want}
}

func clipErrorFromCode(code uint8) error {
	switch code {
	case ClipErrNone:
		return nil
	case ClipErrDataTooLarge:
		return platform.ErrDataTooLarge
	case ClipErrUnsupported:
		return platform.ErrUnsupported
	default:
		return platform.ErrUnavailable
	}
}

func isAllowedImageMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/bmp", "image/tiff":
		return true
	default:
		return false
	}
}

func (s *webClipboardState) settleReadResult(res webClipResult) (resolvedClipRead, bool) {
	req, ok := s.readReqs[res.reqID]
	if !ok {
		return resolvedClipRead{}, false
	}
	delete(s.readReqs, res.reqID)
	if len(s.readReqs) == 0 {
		s.readReqs = nil
	}
	if res.errCode != ClipErrNone {
		return resolvedClipRead{done: req.done, err: clipErrorFromCode(res.errCode)}, true
	}
	var out platform.ClipboardData
	if req.want&platform.ClipboardText != 0 && (res.hasText || res.text != "") {
		out.Text = res.text
		out.HasText = true
	}
	if req.want&platform.ClipboardHTML != 0 {
		out.HTML = res.html
	}
	if req.want&platform.ClipboardImage != 0 && len(res.imageBytes) > 0 {
		if !isAllowedImageMIME(res.imageType) || len(res.imageBytes) > platform.MaxClipboardImageBytes {
			return resolvedClipRead{done: req.done, err: platform.ErrDataTooLarge}, true
		}
		out.ImageType = res.imageType
		out.ImageBytes = res.imageBytes
	}
	if req.want&platform.ClipboardCustom != 0 && len(res.custom) > 0 {
		out.Custom = res.custom
	}
	if err := platform.ValidateReadableClipboardData(out); err != nil {
		return resolvedClipRead{done: req.done, err: err}, true
	}
	return resolvedClipRead{done: req.done, data: out}, true
}

func (s *webClipboardState) applyResult(res webClipResult) (resolvedClipRead, bool, resolvedClipWrite, bool) {
	if res.kind == clipResWrite {
		wr, ok := s.settleWriteResult(res.writeGen, res.ok, res.writtenMask, res.errCode)
		return resolvedClipRead{}, false, wr, ok
	}
	if res.kind == clipResRead {
		rr, ok := s.settleReadResult(res)
		return rr, ok, resolvedClipWrite{}, false
	}
	return resolvedClipRead{}, false, resolvedClipWrite{}, false
}

func makePlaceholderClipResult(res webClipResult) webClipResult {
	if res.kind == clipResRead && res.reqID > 0 {
		return webClipResult{
			kind:        clipResRead,
			reqID:       res.reqID,
			errCode:     ClipErrDataTooLarge,
			estBytes:    clipPlaceholderEstBytes,
			placeholder: true,
		}
	}
	return webClipResult{
		kind:        clipResWrite,
		writeGen:    res.writeGen,
		ok:          false,
		errCode:     ClipErrDataTooLarge,
		estBytes:    clipPlaceholderEstBytes,
		placeholder: true,
	}
}

// pushClipResultLocked enqueues one clipboard receipt while holding Platform.mu.
// On overload it degrades to a minimal placeholder error/failure receipt so
// known writeGen and reqID entries always settle instead of deadlocking.
func (s *webClipboardState) pushClipResultLocked(res webClipResult) {
	if res.placeholder {
		if len(s.clipResults) >= maxClipResultQueue+maxClipPlaceholderExtra {
			return
		}
		s.clipResults = append(s.clipResults, res)
		return
	}
	if s.normalClipResultCount >= maxClipResultQueue || s.clipResultBytes+res.estBytes > maxClipResultQueueBytes {
		if len(s.clipResults) >= maxClipResultQueue+maxClipPlaceholderExtra {
			return
		}
		s.clipResults = append(s.clipResults, makePlaceholderClipResult(res))
		return
	}
	s.clipResults = append(s.clipResults, res)
	s.normalClipResultCount++
	s.clipResultBytes += res.estBytes
}

func (s *webClipboardState) popClipResultLocked() (webClipResult, bool) {
	if len(s.clipResults) == 0 {
		return webClipResult{}, false
	}
	res := s.clipResults[0]
	s.clipResults[0] = webClipResult{}
	s.clipResults = s.clipResults[1:]
	if len(s.clipResults) == 0 {
		s.clipResults = nil
	}
	if !res.placeholder {
		if s.normalClipResultCount > 0 {
			s.normalClipResultCount--
		}
		s.clipResultBytes -= res.estBytes
		if s.clipResultBytes < 0 {
			s.clipResultBytes = 0
		}
	}
	return res, true
}

func (s *webClipboardState) canEnqueuePasteLocked(estBytes int) bool {
	return s.pasteQueueCount < maxPasteQueueCount && s.pasteQueueBytes+estBytes <= maxPasteQueueBytes
}

func (s *webClipboardState) notePasteEnqueuedLocked(estBytes int) {
	s.pasteQueueCount++
	s.pasteQueueBytes += estBytes
}

func (s *webClipboardState) notePasteDequeuedLocked(estBytes int) {
	if s.pasteQueueCount > 0 {
		s.pasteQueueCount--
	}
	s.pasteQueueBytes -= estBytes
	if s.pasteQueueBytes < 0 {
		s.pasteQueueBytes = 0
	}
}

func (s *webClipboardState) clearQueuesLocked() {
	s.clipResults = nil
	s.normalClipResultCount = 0
	s.clipResultBytes = 0
	s.clipResultBurst = 0
	s.pasteQueueCount = 0
	s.pasteQueueBytes = 0
}

// beginTeardown closes quitCh, cancels every pending PendingImage without
// waiting for ClipboardQuitWait, clears ownership/in-flight state, and detaches
// all unresolved read callbacks so the caller can invoke them with ErrCanceled.
func (s *webClipboardState) beginTeardown() []func(platform.ClipboardData, error) {
	s.ensureQuitCh()
	s.quitOnce.Do(func() {
		close(s.quitCh)
	})

	var imgsToCancel []platform.PendingImage
	var canceledReads []func(platform.ClipboardData, error)

	appendUniqueImg := func(img platform.PendingImage) {
		if img == nil || slices.Contains(imgsToCancel, img) {
			return
		}
		imgsToCancel = append(imgsToCancel, img)
	}

	if st := s.staging; st != nil {
		s.staging = nil
		st.settled = true
		appendUniqueImg(st.img)
		for _, req := range st.deferredReads {
			if req.done != nil {
				canceledReads = append(canceledReads, req.done)
			}
		}
		st.deferredReads = nil
	}
	for _, r := range s.retired {
		if r == nil {
			continue
		}
		r.settled = true
		appendUniqueImg(r.img)
		for _, req := range r.deferredReads {
			if req.done != nil {
				canceledReads = append(canceledReads, req.done)
			}
		}
		r.deferredReads = nil
	}
	s.retired = nil

	for _, req := range s.readReqs {
		if req.done != nil {
			canceledReads = append(canceledReads, req.done)
		}
	}
	s.readReqs = nil
	for _, d := range s.pendingDeliveries {
		if d.done != nil {
			canceledReads = append(canceledReads, d.done)
		}
	}
	s.pendingDeliveries = nil
	s.pendingDrainScheduled = false
	s.inFlight = nil
	s.confirmed = nil
	s.ownership = clipUnowned
	s.writeHandler = nil

	for _, img := range imgsToCancel {
		img.Cancel()
	}
	return canceledReads
}

func (s *webClipboardState) abortOnFatal() {
	s.ensureQuitCh()
	s.quitOnce.Do(func() {
		close(s.quitCh)
	})
	if st := s.staging; st != nil {
		st.settled = true
		st.deferredReads = nil
		s.staging = nil
	}
	for _, r := range s.retired {
		if r != nil {
			r.settled = true
			r.deferredReads = nil
		}
	}
	s.retired = nil
	s.readReqs = nil
	s.pendingDeliveries = nil
	s.pendingDrainScheduled = false
	s.inFlight = nil
	s.confirmed = nil
	s.ownership = clipUnowned
	s.writeHandler = nil
}

func validatePasteMsg(msg webPasteMsg) (platform.PasteData, bool) {
	var cd platform.ClipboardData
	cd.Text = msg.text
	cd.HasText = msg.hasText || msg.text != ""
	cd.HTML = msg.html
	if len(msg.urls) > 0 {
		cd.URLs = slices.Clone(msg.urls)
	}
	if len(msg.imageBytes) > 0 {
		if !isAllowedImageMIME(msg.imageType) || len(msg.imageBytes) > platform.MaxClipboardImageBytes {
			return platform.PasteData{}, false
		}
		cd.ImageType = msg.imageType
		cd.ImageBytes = slices.Clone(msg.imageBytes)
	}
	if !cd.HasText && cd.HTML == "" && len(cd.URLs) == 0 && len(cd.ImageBytes) == 0 {
		return platform.PasteData{}, false
	}
	if err := platform.ValidateReadableClipboardData(cd); err != nil {
		return platform.PasteData{}, false
	}
	return platform.PasteData{ClipboardData: cd}, true
}

func (s *webClipboardState) acceptPasteTarget(
	msg webPasteMsg,
	mode webTextMode,
	sessionGen uint64,
	composing bool,
	fieldID string,
	syncPolicyGen uint64,
	fieldFocused func(string) bool,
	stillValid func() bool,
) bool {
	if msg.policyGen != syncPolicyGen {
		return false
	}
	if msg.sessionGen > 0 {
		if mode != textModeIME || sessionGen != msg.sessionGen || composing {
			return false
		}
		if fieldFocused != nil && !fieldFocused(fieldID) {
			return false
		}
		return stillValid == nil || stillValid()
	}
	if mode == textModeOff {
		return true
	}
	// Preserve 2A-1 zero-packet Secure invariant: accept only 0ms synchronous
	// non-image pastes while the Secure field remains focused.
	if mode != textModeSecure || msg.async || len(msg.imageBytes) > 0 {
		return false
	}
	if fieldFocused != nil && !fieldFocused(fieldID) {
		return false
	}
	return stillValid == nil || stillValid()
}
