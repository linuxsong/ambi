package web

import (
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// Shared Web file dialog and stream error codes mirrored in js/host.mjs and js/worker.mjs.
const (
	FileErrNone         uint8 = 0
	FileErrUserCancel   uint8 = 1 // user dismissed dialog -> (nil, nil)
	FileErrAborted      uint8 = 2 // Hide/Close/pagehide/ctx cancel/quit -> (nil, ErrCanceled)
	FileErrUnavailable  uint8 = 3 // platform.ErrUnavailable
	FileErrUnsupported  uint8 = 4 // platform.ErrUnsupported
	FileErrDataTooLarge uint8 = 5 // platform.ErrDataTooLarge
	FileErrClosed       uint8 = 6 // fs.ErrClosed
	FileErrIO           uint8 = 7 // generic read/write/commit I/O error
)

const (
	maxFileHandles    = 64
	maxFileChunkBytes = 256 << 10
	maxFileNameBytes  = 255
	minFSASuffixLen   = 2
	maxFSASuffixLen   = 16
	maxSettledDialogs = 4096
)

var errFileIO = errors.New("platform/web: file I/O failed")

type fileDialogKind uint8

const (
	fileDialogOpen fileDialogKind = iota + 1
	fileDialogSave
)

type fileHandleMode uint8

const (
	fileModeRead fileHandleMode = iota + 1
	fileModeWrite
)

type fileHandleState uint8

type fileDialogKey struct {
	reqID uint64
	kind  fileDialogKind
}

const (
	hOpen fileHandleState = iota + 1
	hOpeningWrite
	hStreamOpen
	hCommitting
	hCommittingClosing
	hCommitted
	hFailed
	hClosed
)

type fileSuffixPlan struct {
	fsaSuffixes    []string
	acceptSuffixes []string
	fsaLossless    bool
	firstValid     string
}

type webFileHandleMeta struct {
	workerFileID uint64
	name         string
	mimeType     string
	size         int64
}

type webFileDialogResult struct {
	reqID         uint64
	kind          fileDialogKind
	errCode       uint8
	hasRemoteSave bool
	files         []webFileHandleMeta
	saveName      string
	saveMIME      string
}

type fileIOResult struct {
	errCode uint8
	data    []byte
}

type pendingFileDialog struct {
	reqID         uint64
	kind          fileDialogKind
	doneOpen      func([]platform.FileHandle, error)
	doneSave      func(platform.FileHandle, error)
	stopAfterFunc func() bool
	parentWin     platform.Window
}

type filePendingDelivery struct {
	kind     fileDialogKind
	doneOpen func([]platform.FileHandle, error)
	doneSave func(platform.FileHandle, error)
	handles  []platform.FileHandle
	handle   platform.FileHandle
	err      error
}

type fileDialogOpenPlan struct {
	reqID      uint64
	suffixPlan fileSuffixPlan
	immediate  bool
}

func (d *pendingFileDialog) toErrDelivery(err error) filePendingDelivery {
	return filePendingDelivery{
		kind:     d.kind,
		doneOpen: d.doneOpen,
		doneSave: d.doneSave,
		err:      err,
	}
}

func (d *pendingFileDialog) stopCancel() {
	if d != nil && d.stopAfterFunc != nil {
		d.stopAfterFunc()
		d.stopAfterFunc = nil
	}
}

func fileErrFromCode(code uint8) error {
	switch code {
	case FileErrNone:
		return nil
	case FileErrAborted:
		return platform.ErrCanceled
	case FileErrUnavailable:
		return platform.ErrUnavailable
	case FileErrUnsupported:
		return platform.ErrUnsupported
	case FileErrDataTooLarge:
		return platform.ErrDataTooLarge
	case FileErrClosed:
		return fs.ErrClosed
	default:
		return errFileIO
	}
}

func isFSASuffixChar(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '+' || b == '.'
}

// normalizeFSASuffix normalizes a file suffix per WICG File System Access rules:
// ensures a leading '.', total length in [2, 16], remaining bytes strictly in
// [A-Za-z0-9+.], and no trailing '.'.
func normalizeFSASuffix(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	s := raw
	if s[0] != '.' {
		s = "." + s
	}
	if len(s) < minFSASuffixLen || len(s) > maxFSASuffixLen || s[len(s)-1] == '.' {
		return "", false
	}
	for i := 1; i < len(s); i++ {
		if !isFSASuffixChar(s[i]) {
			return "", false
		}
	}
	return s, true
}

func isSafeAcceptToken(s string) bool {
	if len(s) < 2 || s[0] != '.' {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b <= 0x20 || b >= 0x7f || b == ',' {
			return false
		}
	}
	return true
}

func planAllowedSuffixes(raw []string) fileSuffixPlan {
	plan := fileSuffixPlan{fsaLossless: true}
	if len(raw) == 0 {
		return plan
	}
	seenFSA := make(map[string]struct{}, len(raw))
	seenAccept := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		if item == "" {
			continue
		}
		if norm, ok := normalizeFSASuffix(item); ok {
			if plan.firstValid == "" {
				plan.firstValid = norm
			}
			if _, dup := seenFSA[norm]; !dup {
				seenFSA[norm] = struct{}{}
				plan.fsaSuffixes = append(plan.fsaSuffixes, norm)
			}
			if _, dup := seenAccept[norm]; !dup {
				seenAccept[norm] = struct{}{}
				plan.acceptSuffixes = append(plan.acceptSuffixes, norm)
			}
			continue
		}
		plan.fsaLossless = false
		fallback := item
		if fallback[0] != '.' {
			fallback = "." + fallback
		}
		if isSafeAcceptToken(fallback) {
			if _, dup := seenAccept[fallback]; !dup {
				seenAccept[fallback] = struct{}{}
				plan.acceptSuffixes = append(plan.acceptSuffixes, fallback)
			}
		}
	}
	return plan
}

func isIllegalFileNameRune(r rune) bool {
	if r < 0x20 || r == 0x7f {
		return true
	}
	switch r {
	case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
		return true
	default:
		return false
	}
}

func trimTrailingSpaceAndDot(s string) string {
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		if r == '.' || unicode.IsSpace(r) {
			s = s[:len(s)-size]
			continue
		}
		break
	}
	return s
}

func truncateUTF8ToBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// Skip invalid lone bytes cleanly rather than preserving broken UTF-8.
			i += size
			continue
		}
		if b.Len()+size > maxBytes {
			break
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

func hasFileExtension(name string) bool {
	dot := strings.LastIndexByte(name, '.')
	return dot > 0 && dot < len(name)-1
}

// sanitizeSaveFileName applies the 6-step cross-platform save filename cleanup
// bounded strictly to 255 UTF-8 bytes (D2929).
func sanitizeSaveFileName(raw string, allowedSuffixes []string) string {
	// Step 1: take last path segment across both '/' and '\'.
	idx := strings.LastIndexAny(raw, `/\`)
	seg := raw
	if idx >= 0 {
		seg = raw[idx+1:]
	}
	// Step 2: strip illegal characters, control/NUL bytes, and invalid UTF-8 bytes.
	var cleaned strings.Builder
	cleaned.Grow(len(seg))
	for i := 0; i < len(seg); {
		r, size := utf8.DecodeRuneInString(seg[i:])
		if r == utf8.RuneError && size == 1 {
			i += size
			continue
		}
		if !isIllegalFileNameRune(r) {
			cleaned.WriteRune(r)
		}
		i += size
	}
	// Step 3: trim leading/trailing whitespace and alternating trailing space/dot.
	name := trimTrailingSpaceAndDot(strings.TrimSpace(cleaned.String()))

	// Step 4: compute suffix budget first, truncate at valid UTF-8 codepoint
	// boundary to <= 255 - len(suffix), then strip newly exposed trailing space/dot.
	firstSuffix := planAllowedSuffixes(allowedSuffixes).firstValid
	suffixBudget := 0
	if firstSuffix != "" && !hasFileExtension(name) {
		suffixBudget = len(firstSuffix)
	}
	maxBase := maxFileNameBytes - suffixBudget
	name = trimTrailingSpaceAndDot(truncateUTF8ToBytes(name, maxBase))

	// Step 5: fall back on empty or dot-only names.
	if name == "" || name == "." || name == ".." {
		name = "download"
	}
	// Step 6: append first valid normalized suffix when extensionless; if
	// truncation stripped the original extension and left no budget for the
	// suffix, re-truncate the base to fit <= 255 - len(suffix) and re-trim.
	if firstSuffix != "" && !hasFileExtension(name) {
		if len(name)+len(firstSuffix) > maxFileNameBytes {
			name = trimTrailingSpaceAndDot(truncateUTF8ToBytes(name, maxFileNameBytes-len(firstSuffix)))
			if name == "" || name == "." || name == ".." {
				name = "download"
			}
		}
		if !hasFileExtension(name) && len(name)+len(firstSuffix) <= maxFileNameBytes {
			name += firstSuffix
		}
	}
	return name
}

// webFileState manages Web streaming file dialogs and FileHandle registries
// (SSOT rows 1..5). Lock order: stream.mu -> files.mu (never reversed).
type webFileState struct {
	// UI thread only (SSOT rows 1 & 3).
	activeDialog          *pendingFileDialog
	nextDialogID          uint64
	pendingDeliveries     []filePendingDelivery
	pendingDrainScheduled bool

	// Protected by mu (SSOT rows 2, 4, 5).
	mu             sync.Mutex
	dialogResults  []webFileDialogResult
	settledDialogs map[fileDialogKey]struct{}
	settledRing    []fileDialogKey
	settledHead    int
	handles        map[uint64]*webFileHandle
	nextHandleID   uint64
	ioOps          map[uint64]chan fileIOResult
	nextOpID       uint64
	quitCh         chan struct{}
	aborted        bool
	abortErr       error

	// Injected bridge hooks (never called while holding mu or stream.mu).
	sendHost func(method string, args ...any) bool
	signal   func()
}

func newWebFileState() webFileState {
	return webFileState{
		quitCh: make(chan struct{}),
	}
}

func (s *webFileState) ensureQuitChLocked() chan struct{} {
	if s.quitCh == nil {
		s.quitCh = make(chan struct{})
	}
	return s.quitCh
}

func (s *webFileState) enqueuePendingDelivery(d filePendingDelivery) {
	if d.kind == fileDialogOpen && d.doneOpen == nil {
		return
	}
	if d.kind == fileDialogSave && d.doneSave == nil {
		return
	}
	s.pendingDeliveries = append(s.pendingDeliveries, d)
}

func (s *webFileState) popPendingDelivery() (filePendingDelivery, bool) {
	if len(s.pendingDeliveries) == 0 {
		return filePendingDelivery{}, false
	}
	d := s.pendingDeliveries[0]
	s.pendingDeliveries[0] = filePendingDelivery{}
	s.pendingDeliveries = s.pendingDeliveries[1:]
	if len(s.pendingDeliveries) == 0 {
		s.pendingDeliveries = nil
	}
	return d, true
}

func (s *webFileState) hasLiveSaveHandleLocked(reqID uint64) bool {
	for _, handle := range s.handles {
		if handle.mode == fileModeWrite && handle.backendID == reqID && handle.state != hClosed {
			return true
		}
	}
	return false
}

func (s *webFileState) hasLiveReadHandleLocked(workerFileID uint64) bool {
	for _, handle := range s.handles {
		if handle.mode == fileModeRead && handle.backendID == workerFileID && handle.state != hClosed {
			return true
		}
	}
	return false
}

func (s *webFileState) isDialogDuplicateLocked(reqID uint64, kind fileDialogKind) bool {
	if kind == fileDialogSave && s.hasLiveSaveHandleLocked(reqID) {
		return true
	}
	_, settled := s.settledDialogs[fileDialogKey{reqID: reqID, kind: kind}]
	return settled
}

func (s *webFileState) markDialogSettledLocked(reqID uint64, kind fileDialogKind) {
	key := fileDialogKey{reqID: reqID, kind: kind}
	if _, exists := s.settledDialogs[key]; exists {
		return
	}
	if s.settledDialogs == nil {
		s.settledDialogs = make(map[fileDialogKey]struct{})
	}
	if len(s.settledRing) < maxSettledDialogs {
		s.settledRing = append(s.settledRing, key)
	} else {
		evicted := s.settledRing[s.settledHead]
		delete(s.settledDialogs, evicted)
		s.settledRing[s.settledHead] = key
		s.settledHead = (s.settledHead + 1) % maxSettledDialogs
	}
	s.settledDialogs[key] = struct{}{}
}

func (s *webFileState) clearSettledDialogsLocked() {
	s.settledDialogs = nil
	s.settledRing = nil
	s.settledHead = 0
}

func (s *webFileState) markDialogSettled(reqID uint64, kind fileDialogKind) {
	s.mu.Lock()
	s.markDialogSettledLocked(reqID, kind)
	s.mu.Unlock()
}

func (s *webFileState) pushDialogResult(res webFileDialogResult) {
	s.mu.Lock()
	if s.isDialogDuplicateLocked(res.reqID, res.kind) {
		s.mu.Unlock()
		return
	}
	for _, queued := range s.dialogResults {
		if queued.reqID == res.reqID && queued.kind == res.kind {
			s.mu.Unlock()
			return
		}
	}
	if s.aborted {
		s.mu.Unlock()
		s.releaseRemoteDialogFiles(res)
		return
	}
	s.dialogResults = append(s.dialogResults, res)
	sig := s.signal
	s.mu.Unlock()
	if sig != nil {
		sig()
	}
}

func (s *webFileState) popDialogResult() (webFileDialogResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.dialogResults) == 0 {
		return webFileDialogResult{}, false
	}
	res := s.dialogResults[0]
	s.dialogResults[0] = webFileDialogResult{}
	s.dialogResults = s.dialogResults[1:]
	if len(s.dialogResults) == 0 {
		s.dialogResults = nil
	}
	return res, true
}

func (s *webFileState) deliverIOResult(opID uint64, res fileIOResult) {
	s.mu.Lock()
	ch, ok := s.ioOps[opID]
	if ok {
		delete(s.ioOps, opID)
		if len(s.ioOps) == 0 {
			s.ioOps = nil
		}
	}
	s.mu.Unlock()
	if ok {
		ch <- res
	}
}

// abortAllIO idempotently transitions file I/O into the aborted state and wakes
// all blocked runFileIO and hCommittingClosing waiters immediately.
func (s *webFileState) abortAllIO(err error) {
	if err == nil {
		err = platform.ErrCanceled
	}
	s.mu.Lock()
	if s.aborted {
		s.mu.Unlock()
		return
	}
	s.aborted = true
	s.abortErr = err
	ch := s.ensureQuitChLocked()
	close(ch)
	s.ioOps = nil
	s.mu.Unlock()
}

func (s *webFileState) sendHostFire(method string, args ...any) {
	s.mu.Lock()
	send := s.sendHost
	s.mu.Unlock()
	if send != nil {
		_ = send(method, args...)
	}
}

func (s *webFileState) releaseRemoteDialogFiles(res webFileDialogResult) {
	if res.kind == fileDialogOpen {
		s.mu.Lock()
		if s.isDialogDuplicateLocked(res.reqID, res.kind) {
			s.mu.Unlock()
			return
		}
		var toRelease []uint64
		for _, meta := range res.files {
			if meta.workerFileID > 0 && !s.hasLiveReadHandleLocked(meta.workerFileID) {
				toRelease = append(toRelease, meta.workerFileID)
			}
		}
		if len(toRelease) > 0 && res.reqID > 0 {
			s.markDialogSettledLocked(res.reqID, res.kind)
		}
		s.mu.Unlock()
		for _, fid := range toRelease {
			s.sendHostFire("fileRelease", float64(fid))
		}
		return
	}
	if res.kind == fileDialogSave && res.hasRemoteSave && res.reqID > 0 {
		s.mu.Lock()
		if s.isDialogDuplicateLocked(res.reqID, res.kind) {
			s.mu.Unlock()
			return
		}
		s.markDialogSettledLocked(res.reqID, res.kind)
		s.mu.Unlock()
		s.sendHostFire("fileWriteAbort", float64(res.reqID))
	}
}

func (s *webFileState) allocDialogID() uint64 {
	s.nextDialogID++
	return s.nextDialogID
}

func (s *webFileState) prepareOpenDialog(
	ctxCanceled bool,
	opts platform.OpenOptions,
	parentWin platform.Window,
	done func([]platform.FileHandle, error),
) fileDialogOpenPlan {
	if ctxCanceled {
		s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogOpen, doneOpen: done, err: platform.ErrCanceled})
		return fileDialogOpenPlan{immediate: true}
	}
	if s.activeDialog != nil || s.nextDialogID >= maxSafeJSInt {
		s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogOpen, doneOpen: done, err: platform.ErrUnavailable})
		return fileDialogOpenPlan{immediate: true}
	}
	if opts.Directories {
		s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogOpen, doneOpen: done, err: platform.ErrUnsupported})
		return fileDialogOpenPlan{immediate: true}
	}
	reqID := s.allocDialogID()
	s.activeDialog = &pendingFileDialog{
		reqID:     reqID,
		kind:      fileDialogOpen,
		doneOpen:  done,
		parentWin: parentWin,
	}
	return fileDialogOpenPlan{reqID: reqID, suffixPlan: planAllowedSuffixes(opts.AllowedSuffixes)}
}

func (s *webFileState) prepareSaveDialog(
	ctxCanceled bool,
	opts platform.SaveOptions,
	parentWin platform.Window,
	done func(platform.FileHandle, error),
) fileDialogOpenPlan {
	if ctxCanceled {
		s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogSave, doneSave: done, err: platform.ErrCanceled})
		return fileDialogOpenPlan{immediate: true}
	}
	if s.activeDialog != nil || s.nextDialogID >= maxSafeJSInt {
		s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogSave, doneSave: done, err: platform.ErrUnavailable})
		return fileDialogOpenPlan{immediate: true}
	}
	reqID := s.allocDialogID()
	s.activeDialog = &pendingFileDialog{
		reqID:     reqID,
		kind:      fileDialogSave,
		doneSave:  done,
		parentWin: parentWin,
	}
	return fileDialogOpenPlan{reqID: reqID, suffixPlan: planAllowedSuffixes(opts.AllowedSuffixes)}
}

func (s *webFileState) cancelActiveDialogByID(reqID uint64) (filePendingDelivery, bool) {
	dlg := s.activeDialog
	if dlg == nil || dlg.reqID != reqID {
		return filePendingDelivery{}, false
	}
	s.activeDialog = nil
	dlg.stopCancel()
	s.sendHostFire("cancelFileDialog", float64(reqID), false)
	return dlg.toErrDelivery(platform.ErrCanceled), true
}

func (s *webFileState) cancelRelayForWindow(w platform.Window) {
	dlg := s.activeDialog
	if dlg == nil {
		return
	}
	if dlg.parentWin != nil && dlg.parentWin != w {
		return
	}
	s.sendHostFire("cancelFileDialog", float64(dlg.reqID), true)
}

func (s *webFileState) settleDialogResult(res webFileDialogResult) (filePendingDelivery, bool) {
	s.mu.Lock()
	dup := s.isDialogDuplicateLocked(res.reqID, res.kind)
	s.mu.Unlock()
	if dup {
		return filePendingDelivery{}, false
	}
	dlg := s.activeDialog
	if dlg == nil || dlg.reqID != res.reqID || dlg.kind != res.kind {
		s.releaseRemoteDialogFiles(res)
		return filePendingDelivery{}, false
	}
	s.activeDialog = nil
	dlg.stopCancel()

	if res.errCode == FileErrUserCancel {
		s.releaseRemoteDialogFiles(res)
		s.markDialogSettled(res.reqID, res.kind)
		return dlg.toErrDelivery(nil), true
	}
	if res.errCode != FileErrNone {
		s.releaseRemoteDialogFiles(res)
		s.markDialogSettled(res.reqID, res.kind)
		return dlg.toErrDelivery(fileErrFromCode(res.errCode)), true
	}
	var out filePendingDelivery
	if res.kind == fileDialogOpen {
		out = s.acceptOpenFiles(dlg, res)
	} else {
		out = s.acceptSaveFile(dlg, res)
	}
	s.markDialogSettled(res.reqID, res.kind)
	return out, true
}

func (s *webFileState) acceptOpenFiles(dlg *pendingFileDialog, res webFileDialogResult) filePendingDelivery {
	n := len(res.files)
	if n == 0 {
		return dlg.toErrDelivery(nil)
	}
	s.mu.Lock()
	overCap := len(s.handles)+n > maxFileHandles || s.nextHandleID > maxSafeJSInt-uint64(n)
	if overCap {
		s.mu.Unlock()
		s.releaseRemoteDialogFiles(res)
		return dlg.toErrDelivery(platform.ErrDataTooLarge)
	}
	if s.handles == nil {
		s.handles = make(map[uint64]*webFileHandle, n)
	}
	out := make([]platform.FileHandle, 0, n)
	for _, meta := range res.files {
		s.nextHandleID++
		h := &webFileHandle{
			stateRef:  s,
			id:        s.nextHandleID,
			mode:      fileModeRead,
			backendID: meta.workerFileID,
			name:      meta.name,
			mimeType:  meta.mimeType,
			size:      meta.size,
			state:     hOpen,
			closedCh:  make(chan struct{}),
		}
		s.handles[h.id] = h
		out = append(out, h)
	}
	s.mu.Unlock()
	return filePendingDelivery{kind: fileDialogOpen, doneOpen: dlg.doneOpen, handles: out}
}

func (s *webFileState) acceptSaveFile(dlg *pendingFileDialog, res webFileDialogResult) filePendingDelivery {
	s.mu.Lock()
	overCap := len(s.handles)+1 > maxFileHandles || s.nextHandleID >= maxSafeJSInt
	if overCap {
		s.mu.Unlock()
		s.releaseRemoteDialogFiles(res)
		return dlg.toErrDelivery(platform.ErrDataTooLarge)
	}
	if s.handles == nil {
		s.handles = make(map[uint64]*webFileHandle)
	}
	s.nextHandleID++
	h := &webFileHandle{
		stateRef:  s,
		id:        s.nextHandleID,
		mode:      fileModeWrite,
		backendID: res.reqID,
		name:      res.saveName,
		mimeType:  res.saveMIME,
		size:      -1,
		state:     hOpen,
		closedCh:  make(chan struct{}),
	}
	s.handles[h.id] = h
	s.mu.Unlock()
	return filePendingDelivery{kind: fileDialogSave, doneSave: dlg.doneSave, handle: h}
}

func (s *webFileState) runFileIO(
	method string,
	buildArgs func(opID uint64) []any,
	handleClosedCh <-chan struct{},
	streamClosedCh <-chan struct{},
) (fileIOResult, error) {
	s.mu.Lock()
	if s.aborted {
		err := s.abortErr
		if err == nil {
			err = platform.ErrCanceled
		}
		s.mu.Unlock()
		return fileIOResult{}, err
	}
	if s.nextOpID >= maxSafeJSInt {
		s.mu.Unlock()
		return fileIOResult{}, platform.ErrUnavailable
	}
	s.nextOpID++
	opID := s.nextOpID
	opCh := make(chan fileIOResult, 1)
	if s.ioOps == nil {
		s.ioOps = make(map[uint64]chan fileIOResult)
	}
	s.ioOps[opID] = opCh
	quitCh := s.ensureQuitChLocked()
	send := s.sendHost
	s.mu.Unlock()

	cleanupOp := func() {
		s.mu.Lock()
		delete(s.ioOps, opID)
		if len(s.ioOps) == 0 {
			s.ioOps = nil
		}
		s.mu.Unlock()
	}

	if send == nil || !send(method, buildArgs(opID)...) {
		cleanupOp()
		s.mu.Lock()
		aborted := s.aborted
		abortErr := s.abortErr
		s.mu.Unlock()
		if aborted {
			if abortErr == nil {
				abortErr = platform.ErrCanceled
			}
			return fileIOResult{}, abortErr
		}
		return fileIOResult{}, platform.ErrUnavailable
	}

	select {
	case res := <-opCh:
		cleanupOp()
		return res, nil
	case <-quitCh:
		cleanupOp()
		return fileIOResult{}, platform.ErrCanceled
	case <-handleClosedCh:
		cleanupOp()
		return fileIOResult{}, fs.ErrClosed
	case <-streamClosedCh:
		cleanupOp()
		return fileIOResult{}, fs.ErrClosed
	}
}

func (s *webFileState) drainForTeardown() (deliveries []filePendingDelivery, remoteResults []webFileDialogResult, openHandles []*webFileHandle) {
	if dlg := s.activeDialog; dlg != nil {
		s.activeDialog = nil
		dlg.stopCancel()
		deliveries = append(deliveries, dlg.toErrDelivery(platform.ErrCanceled))
	}
	for _, d := range s.pendingDeliveries {
		d.err = platform.ErrCanceled
		deliveries = append(deliveries, d)
	}
	s.pendingDeliveries = nil
	s.pendingDrainScheduled = false

	s.mu.Lock()
	remoteResults = s.dialogResults
	s.dialogResults = nil
	s.clearSettledDialogsLocked()
	for _, h := range s.handles {
		openHandles = append(openHandles, h)
	}
	s.mu.Unlock()
	return deliveries, remoteResults, openHandles
}

func (s *webFileState) releaseTeardownRemoteDialogs(remoteResults []webFileDialogResult) {
	for _, res := range remoteResults {
		s.releaseRemoteDialogFiles(res)
	}
	s.mu.Lock()
	s.clearSettledDialogsLocked()
	s.mu.Unlock()
}

func (s *webFileState) activeHandleCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.handles)
}

type webFileHandle struct {
	stateRef  *webFileState
	id        uint64
	mode      fileHandleMode
	backendID uint64
	name      string
	mimeType  string
	size      int64

	// Protected by stateRef.mu (files.mu).
	state            fileHandleState
	writeErr         error
	closedCh         chan struct{}
	closedChDone     bool
	commitDoneCh     chan struct{}
	commitDoneClosed bool
}

func (h *webFileHandle) Name() string     { return h.name }
func (h *webFileHandle) MIMEType() string { return h.mimeType }
func (h *webFileHandle) Size() int64 {
	if h.mode == fileModeWrite {
		return -1
	}
	return h.size
}
func (h *webFileHandle) Path() string { return "" }

func (h *webFileHandle) closeClosedChLocked() {
	if h.closedCh != nil && !h.closedChDone {
		h.closedChDone = true
		close(h.closedCh)
	}
}

func (h *webFileHandle) closeCommitDoneLocked() {
	if h.commitDoneCh != nil && !h.commitDoneClosed {
		h.commitDoneClosed = true
		close(h.commitDoneCh)
	}
}

func (h *webFileHandle) removeFromTableLocked() {
	delete(h.stateRef.handles, h.id)
	if len(h.stateRef.handles) == 0 {
		h.stateRef.handles = nil
	}
}

func (h *webFileHandle) OpenRead() (io.ReadCloser, error) {
	s := h.stateRef
	s.mu.Lock()
	if h.state == hClosed {
		s.mu.Unlock()
		return nil, fs.ErrClosed
	}
	if h.mode != fileModeRead {
		s.mu.Unlock()
		return nil, platform.ErrUnsupported
	}
	s.mu.Unlock()
	return &webFileReader{
		handle:   h,
		closedCh: make(chan struct{}),
	}, nil
}

func (h *webFileHandle) OpenWrite() (io.WriteCloser, error) {
	s := h.stateRef
	s.mu.Lock()
	if h.state == hClosed {
		s.mu.Unlock()
		return nil, fs.ErrClosed
	}
	if h.mode != fileModeWrite {
		s.mu.Unlock()
		return nil, platform.ErrUnsupported
	}
	if h.state != hOpen {
		err := platform.ErrUnavailable
		if h.state == hCommitted {
			err = fs.ErrClosed
		} else if h.state == hFailed && h.writeErr != nil {
			err = h.writeErr
		}
		s.mu.Unlock()
		return nil, err
	}
	h.state = hOpeningWrite
	closedCh := h.closedCh
	s.mu.Unlock()

	res, err := s.runFileIO(
		"fileWriteOpen",
		func(opID uint64) []any {
			return []any{float64(opID), float64(h.backendID), h.name, h.mimeType}
		},
		closedCh,
		nil,
	)

	openErr := err
	if openErr == nil && res.errCode != FileErrNone {
		openErr = fileErrFromCode(res.errCode)
	}

	s.mu.Lock()
	if h.state != hOpeningWrite {
		s.mu.Unlock()
		if openErr == nil {
			s.sendHostFire("fileWriteAbort", float64(h.backendID))
		}
		return nil, fs.ErrClosed
	}
	if openErr != nil {
		h.state = hFailed
		h.writeErr = openErr
		s.mu.Unlock()
		s.sendHostFire("fileWriteAbort", float64(h.backendID))
		return nil, openErr
	}
	h.state = hStreamOpen
	s.mu.Unlock()

	return &webFileWriter{
		handle:   h,
		closedCh: make(chan struct{}),
	}, nil
}

func (h *webFileHandle) Close() error {
	s := h.stateRef
	s.mu.Lock()
	if h.state == hClosed {
		s.mu.Unlock()
		return nil
	}
	if h.mode == fileModeRead {
		h.state = hClosed
		h.closeClosedChLocked()
		h.removeFromTableLocked()
		backendID := h.backendID
		s.mu.Unlock()
		s.sendHostFire("fileRelease", float64(backendID))
		return nil
	}

	switch h.state {
	case hCommitted, hFailed:
		h.state = hClosed
		h.closeClosedChLocked()
		h.removeFromTableLocked()
		s.mu.Unlock()
		return nil
	case hOpen, hOpeningWrite, hStreamOpen:
		h.state = hClosed
		h.closeClosedChLocked()
		h.removeFromTableLocked()
		backendID := h.backendID
		s.mu.Unlock()
		s.sendHostFire("fileWriteAbort", float64(backendID))
		return nil
	case hCommitting, hCommittingClosing:
		h.state = hCommittingClosing
		commitDone := h.commitDoneCh
		quitCh := s.ensureQuitChLocked()
		s.mu.Unlock()
		select {
		case <-commitDone:
		case <-quitCh:
		}
		s.mu.Lock()
		if h.state == hCommittingClosing {
			h.state = hClosed
			h.closeClosedChLocked()
			h.removeFromTableLocked()
		}
		s.mu.Unlock()
		return nil
	default:
		s.mu.Unlock()
		return nil
	}
}

type webFileReader struct {
	handle *webFileHandle

	// Lock order: r.mu -> handle.stateRef.mu (files.mu).
	// r.mu is never held across runFileIO blocking waits.
	mu       sync.Mutex
	offset   int64
	closed   bool
	closedCh chan struct{}
}

func (r *webFileReader) Read(p []byte) (int, error) {
	h := r.handle
	s := h.stateRef

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, fs.ErrClosed
	}
	s.mu.Lock()
	if h.state == hClosed {
		s.mu.Unlock()
		r.mu.Unlock()
		return 0, fs.ErrClosed
	}
	hClosedCh := h.closedCh
	s.mu.Unlock()
	offset := r.offset
	rClosedCh := r.closedCh
	r.mu.Unlock()

	if len(p) == 0 {
		return 0, nil
	}
	want := min(len(p), maxFileChunkBytes)
	res, err := s.runFileIO(
		"fileReadChunk",
		func(opID uint64) []any {
			return []any{float64(opID), float64(h.backendID), float64(offset), float64(want)}
		},
		hClosedCh,
		rClosedCh,
	)
	if err != nil {
		return 0, err
	}
	if res.errCode != FileErrNone {
		return 0, fileErrFromCode(res.errCode)
	}
	if len(res.data) > want {
		return 0, errFileIO
	}
	if len(res.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, res.data)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, fs.ErrClosed
	}
	r.offset += int64(n)
	r.mu.Unlock()
	return n, nil
}

func (r *webFileReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	ch := r.closedCh
	r.mu.Unlock()
	close(ch)
	return nil
}

type webFileWriter struct {
	handle *webFileHandle

	// Lock order: w.mu -> handle.stateRef.mu (files.mu).
	// w.mu is never held across runFileIO blocking waits.
	mu       sync.Mutex
	closed   bool
	closedCh chan struct{}
}

func (w *webFileWriter) checkOpen() (chan struct{}, chan struct{}, error) {
	h := w.handle
	s := h.stateRef
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil, nil, fs.ErrClosed
	}
	s.mu.Lock()
	if h.state == hFailed {
		err := h.writeErr
		if err == nil {
			err = errFileIO
		}
		s.mu.Unlock()
		w.mu.Unlock()
		return nil, nil, err
	}
	if h.state != hStreamOpen {
		s.mu.Unlock()
		w.mu.Unlock()
		return nil, nil, fs.ErrClosed
	}
	hClosedCh := h.closedCh
	s.mu.Unlock()
	wClosedCh := w.closedCh
	w.mu.Unlock()
	return hClosedCh, wClosedCh, nil
}

func (w *webFileWriter) failWrite(err error) {
	h := w.handle
	s := h.stateRef
	s.mu.Lock()
	shouldAbort := h.state == hStreamOpen
	if shouldAbort {
		h.state = hFailed
		h.writeErr = err
	}
	backendID := h.backendID
	s.mu.Unlock()
	if shouldAbort {
		s.sendHostFire("fileWriteAbort", float64(backendID))
	}
}

func (w *webFileWriter) Write(p []byte) (int, error) {
	hClosedCh, wClosedCh, err := w.checkOpen()
	if err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	h := w.handle
	s := h.stateRef
	written := 0
	for written < len(p) {
		if written > 0 {
			hClosedCh, wClosedCh, err = w.checkOpen()
			if err != nil {
				return written, err
			}
		}
		chunk := p[written:min(written+maxFileChunkBytes, len(p))]
		res, ioErr := s.runFileIO(
			"fileWriteChunk",
			func(opID uint64) []any {
				return []any{float64(opID), float64(h.backendID), chunk}
			},
			hClosedCh,
			wClosedCh,
		)
		if ioErr != nil {
			w.failWrite(ioErr)
			return written, ioErr
		}
		if res.errCode != FileErrNone {
			chunkErr := fileErrFromCode(res.errCode)
			w.failWrite(chunkErr)
			return written, chunkErr
		}
		written += len(chunk)
	}
	return written, nil
}

func (w *webFileWriter) Close() error {
	h := w.handle
	s := h.stateRef

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return fs.ErrClosed
	}
	w.closed = true
	wClosedCh := w.closedCh
	w.mu.Unlock()
	close(wClosedCh)

	s.mu.Lock()
	if h.state == hFailed {
		err := h.writeErr
		if err == nil {
			err = errFileIO
		}
		s.mu.Unlock()
		return err
	}
	if h.state != hStreamOpen {
		s.mu.Unlock()
		return fs.ErrClosed
	}
	h.state = hCommitting
	h.commitDoneCh = make(chan struct{})
	h.commitDoneClosed = false
	backendID := h.backendID
	s.mu.Unlock()

	// Commit must wait only on opCh/quitCh, never on h.closedCh.
	res, ioErr := s.runFileIO(
		"fileWriteCommit",
		func(opID uint64) []any {
			return []any{float64(opID), float64(backendID)}
		},
		nil,
		nil,
	)

	var retErr error
	finalState := hCommitted
	if ioErr != nil {
		retErr = ioErr
		finalState = hFailed
	} else if res.errCode != FileErrNone {
		retErr = fileErrFromCode(res.errCode)
		finalState = hFailed
	}

	s.mu.Lock()
	switch h.state {
	case hCommittingClosing:
		h.state = hClosed
		h.closeClosedChLocked()
		h.removeFromTableLocked()
	case hCommitting:
		h.state = finalState
		if retErr != nil {
			h.writeErr = retErr
		}
	case hClosed:
		// Preserve terminal hClosed state when abortAllIO + FileHandle.Close()
		// finished before Writer.Close() returned.
	default:
		// Unreachable under the state machine (only committing/closed states arrive here).
	}
	h.closeCommitDoneLocked()
	s.mu.Unlock()

	if ioErr != nil {
		s.sendHostFire("fileWriteAbort", float64(backendID))
	}
	return retErr
}
