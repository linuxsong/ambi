package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/linuxsong/ambi/internal/platform"
)

const maxClipboardVirtualFileBytes = platform.MaxDataPackageBytes

// memFileHandle is an independent read-only virtual FileHandle synthesized on
// each headless clipboard read from snapshot bytes (zero raw handle caching).
type memFileHandle struct {
	name     string
	mimeType string
	data     []byte
	closed   atomic.Bool
}

func (m *memFileHandle) Name() string     { return m.name }
func (m *memFileHandle) MIMEType() string { return m.mimeType }
func (m *memFileHandle) Size() int64      { return int64(len(m.data)) }
func (m *memFileHandle) Path() string     { return "" }

func (m *memFileHandle) OpenRead() (io.ReadCloser, error) {
	if m.closed.Load() {
		return nil, fs.ErrClosed
	}
	return io.NopCloser(bytes.NewReader(m.data)), nil
}

func (m *memFileHandle) OpenWrite() (io.WriteCloser, error) {
	if m.closed.Load() {
		return nil, fs.ErrClosed
	}
	return nil, ErrUnsupported
}

func (m *memFileHandle) Close() error {
	m.closed.Store(true)
	return nil
}

type clipboardFileEntry struct {
	path     string
	name     string
	mimeType string
	data     []byte
}

type clipboardSnapshot struct {
	text      string
	hasText   bool
	html      string
	image     image.Image
	urls      []string
	files     []clipboardFileEntry
	custom    map[string][]byte
	sensitive bool
}

func (s clipboardSnapshot) formats() DataFormat {
	var f DataFormat
	if s.hasText || s.text != "" {
		f |= DataFormatText
	}
	if s.image != nil {
		f |= DataFormatImage
	}
	if s.html != "" {
		f |= DataFormatHTML
	}
	if len(s.urls) > 0 {
		f |= DataFormatURLs
	}
	if len(s.files) > 0 {
		f |= DataFormatFiles
	}
	if len(s.custom) > 0 {
		f |= DataFormatCustom
	}
	return f
}

func cloneClipboardImage(src image.Image) image.Image {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	return dst
}

func (s clipboardSnapshot) toDataPackage(want DataFormat) DataPackage {
	var out DataPackage
	out.Sensitive = s.sensitive
	if want&DataFormatText != 0 && (s.hasText || s.text != "") {
		out.Text = s.text
		out.hasText = true
	}
	if want&DataFormatHTML != 0 {
		out.HTML = s.html
	}
	if want&DataFormatImage != 0 {
		out.Image = cloneClipboardImage(s.image)
	}
	if want&DataFormatURLs != 0 && len(s.urls) > 0 {
		out.URLs = slices.Clone(s.urls)
	}
	if want&DataFormatFiles != 0 && len(s.files) > 0 {
		files := make([]FileHandle, 0, len(s.files))
		for _, e := range s.files {
			if e.path != "" {
				files = append(files, LocalFile(e.path))
				continue
			}
			files = append(files, &memFileHandle{
				name:     e.name,
				mimeType: e.mimeType,
				data:     slices.Clone(e.data),
			})
		}
		out.Files = files
	}
	if want&DataFormatCustom != 0 && len(s.custom) > 0 {
		out.Custom = cloneNonEmptyCustomMap(s.custom)
	}
	return out
}

func snapshotFromPrepared(prep preparedDataPackage, files []clipboardFileEntry) clipboardSnapshot {
	return clipboardSnapshot{
		text:      prep.text,
		hasText:   prep.hasText,
		html:      prep.html,
		image:     prep.image,
		urls:      prep.urls,
		files:     files,
		custom:    prep.custom,
		sensitive: prep.sensitive,
	}
}

func extractMemFileEntries(specs []preparedFileSpec) ([]clipboardFileEntry, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]clipboardFileEntry, 0, len(specs))
	virtualTotal := 0
	for _, spec := range specs {
		if spec.path != "" {
			out = append(out, clipboardFileEntry{path: spec.path})
			continue
		}
		rc, err := spec.handle.OpenRead()
		if err != nil {
			return nil, err
		}
		remaining := platform.MaxDataPackageBytes - virtualTotal
		b, readErr := platform.ReadLimited(rc, remaining)
		closeErr := rc.Close()
		if readErr != nil {
			return nil, errors.Join(readErr, closeErr)
		}
		if closeErr != nil {
			return nil, closeErr
		}
		virtualTotal += len(b)
		out = append(out, clipboardFileEntry{
			name:     spec.handle.Name(),
			mimeType: spec.handle.MIMEType(),
			data:     b,
		})
	}
	return out, nil
}

func extractPlatformFilePaths(specs []preparedFileSpec) ([]string, []clipboardFileEntry, error) {
	if len(specs) == 0 {
		return nil, nil, nil
	}
	paths := make([]string, 0, len(specs))
	entries := make([]clipboardFileEntry, 0, len(specs))
	for _, spec := range specs {
		if spec.path == "" {
			return nil, nil, fmt.Errorf("%w: native clipboard requires file handles with local paths", ErrUnsupported)
		}
		paths = append(paths, spec.path)
		entries = append(entries, clipboardFileEntry{path: spec.path})
	}
	return paths, entries, nil
}

type memQueuedWrite struct {
	gen  uint64
	kind platform.ClipboardWriteKind
	snap clipboardSnapshot
}

// memClipboard is the sole clipboard authority in headless mode (a.plat == nil),
// supporting both synchronous and simulated AsyncClipboard modes without ever
// touching appClipboardState.last.
type memClipboard struct {
	confirmed    clipboardSnapshot
	owned        bool
	writeErr     error
	asyncMode    bool
	modeGen      uint64
	queuedWrites []memQueuedWrite
	writeHandler func(platform.ClipboardWriteResult)
}

func (m *memClipboard) setAsyncMode(on bool) {
	if m.asyncMode == on {
		return
	}
	m.asyncMode = on
	m.modeGen++
}

func (m *memClipboard) write(snap clipboardSnapshot) (settledSync bool, err error) {
	if m.writeErr != nil {
		return false, m.writeErr
	}
	if m.asyncMode {
		m.queuedWrites = append(m.queuedWrites, memQueuedWrite{
			gen:  m.modeGen,
			kind: platform.ClipboardWriteSet,
			snap: snap,
		})
		return false, nil
	}
	m.confirmed = snap
	m.owned = true
	return true, nil
}

func (m *memClipboard) clear() (settledSync bool, err error) {
	if m.writeErr != nil {
		return false, m.writeErr
	}
	if m.asyncMode {
		m.queuedWrites = append(m.queuedWrites, memQueuedWrite{
			gen:  m.modeGen,
			kind: platform.ClipboardWriteClear,
		})
		return false, nil
	}
	m.confirmed = clipboardSnapshot{}
	m.owned = false
	return true, nil
}

func (m *memClipboard) settleAsyncWrite(err error) bool {
	if len(m.queuedWrites) == 0 {
		return false
	}
	item := m.queuedWrites[0]
	m.queuedWrites[0] = memQueuedWrite{}
	m.queuedWrites = m.queuedWrites[1:]
	if len(m.queuedWrites) == 0 {
		m.queuedWrites = nil
	}
	if item.gen != m.modeGen {
		if m.writeHandler != nil {
			m.writeHandler(platform.ClipboardWriteResult{
				Kind: item.kind,
				Err:  ErrCanceled,
			})
		}
		return true
	}
	if err != nil {
		if m.writeHandler != nil {
			m.writeHandler(platform.ClipboardWriteResult{
				Kind: item.kind,
				Err:  err,
			})
		}
		return true
	}
	if item.kind == platform.ClipboardWriteClear {
		m.confirmed = clipboardSnapshot{}
		m.owned = false
		if m.writeHandler != nil {
			m.writeHandler(platform.ClipboardWriteResult{
				Kind: platform.ClipboardWriteClear,
			})
		}
		return true
	}
	m.confirmed = item.snap
	m.owned = true
	if m.writeHandler != nil {
		m.writeHandler(platform.ClipboardWriteResult{
			Kind:    platform.ClipboardWriteSet,
			Formats: platform.ClipboardFormat(item.snap.formats()),
		})
	}
	return true
}

func (m *memClipboard) setExternal(snap clipboardSnapshot) {
	m.confirmed = snap
	m.owned = false
}

func (m *memClipboard) clearExternal() {
	m.confirmed = clipboardSnapshot{}
	m.owned = false
}

func (m *memClipboard) reset() {
	m.confirmed = clipboardSnapshot{}
	m.owned = false
	m.writeErr = nil
	m.queuedWrites = nil
	m.writeHandler = nil
}

type clipImageState uint32

const (
	clipImageEncoding clipImageState = iota
	clipImageDone
	clipImageCanceled
)

// clipboardImage encodes an image to PNG off the UI thread while implementing
// platform.PendingImage and sharing encodeErr() with M1.6c-2 Window.Share.
type clipboardImage struct {
	img        image.Image
	state      atomic.Uint32
	doneOnce   sync.Once
	done       chan struct{}
	png        []byte
	err        error
	onTerminal func(next clipImageState, err error)
}

var _ platform.PendingImage = (*clipboardImage)(nil)

type boundedCancelWriter struct {
	buf   bytes.Buffer
	state *atomic.Uint32
	limit int
}

func (w *boundedCancelWriter) Write(p []byte) (int, error) {
	if w.state.Load() == uint32(clipImageCanceled) {
		return 0, ErrCanceled
	}
	if w.buf.Len()+len(p) > w.limit {
		return 0, ErrDataTooLarge
	}
	return w.buf.Write(p)
}

func (c *clipboardImage) finishDone() {
	c.doneOnce.Do(func() {
		close(c.done)
	})
}

// completeTerminal is the single winner-only terminal state transition for c.
// Only the CAS winner writes terminal fields, runs onTerminal (enqueueing
// UI-thread activeImages removal and reporting any non-canceled encode error),
// and closes done; CAS losers return immediately without touching c.png,
// c.err, or c.done.
func (c *clipboardImage) completeTerminal(next clipImageState, pngBytes []byte, err error) {
	if !c.state.CompareAndSwap(uint32(clipImageEncoding), uint32(next)) {
		return
	}
	c.png = pngBytes
	c.err = err
	if c.onTerminal != nil {
		c.onTerminal(next, err)
	}
	c.finishDone()
}

func (c *clipboardImage) Done() <-chan struct{} { return c.done }

func (c *clipboardImage) PNG() []byte {
	<-c.done
	if c.state.Load() != uint32(clipImageDone) || c.err != nil {
		return nil
	}
	return c.png
}

func (c *clipboardImage) Image() image.Image { return c.img }

func (c *clipboardImage) Cancel() {
	c.completeTerminal(clipImageCanceled, nil, ErrCanceled)
}

// encodeErr returns the terminal encoding error after <-c.Done() closes
// (nil on success, ErrCanceled on cancel, or the encode/panic error).
// Shared with M1.6c-2 Window.Share.
func (c *clipboardImage) encodeErr() error {
	<-c.done
	return c.err
}

func (a *App) reportBackgroundClipboardError(err error, isHeadless bool) {
	if err == nil || errors.Is(err, ErrCanceled) {
		return
	}
	writeFallback := func() {
		if !isHeadless {
			_, _ = fmt.Fprintln(a.stderrWriter(), "ambi:", err)
		}
	}
	if !a.postBackgroundDiagnostic(func() {
		a.recordAppError(err)
	}, writeFallback) {
		writeFallback()
	}
}

// encodeClipboardImage starts off-UI PNG encoding for img, registers ci in
// a.clipboard.activeImages (when a != nil), and guarantees 1:1 UI-thread
// removal is enqueued BEFORE ci.done closes regardless of whether encoding
// completes or PendingImage.Cancel wins the terminal transition.
func encodeClipboardImage(a *App, img image.Image) *clipboardImage {
	ci := &clipboardImage{
		img:  img,
		done: make(chan struct{}),
	}
	isHeadless := false
	if a != nil {
		isHeadless = a.hasHeadlessWindow()
		if a.clipboard.activeImages == nil {
			a.clipboard.activeImages = make(map[*clipboardImage]struct{})
		}
		a.clipboard.activeImages[ci] = struct{}{}
		ci.onTerminal = func(next clipImageState, err error) {
			a.postExternal(func() {
				delete(a.clipboard.activeImages, ci)
				if a.clipboard.lastPendingImg == ci {
					a.clipboard.lastPendingImg = nil
					if next != clipImageDone || err != nil {
						a.clipboard.last.image = nil
					}
				}
			})
			if next == clipImageDone && err != nil {
				a.reportBackgroundClipboardError(err, isHeadless)
			}
		}
	}
	go func() {
		var (
			encoded   []byte
			encodeErr error
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					encodeErr = fmt.Errorf("core: clipboard image encode panic: %v", r)
				}
			}()
			w := boundedCancelWriter{
				state: &ci.state,
				limit: platform.MaxClipboardImageBytes,
			}
			if err := png.Encode(&w, img); err != nil {
				encodeErr = err
				return
			}
			encoded = w.buf.Bytes()
		}()

		ci.completeTerminal(clipImageDone, encoded, encodeErr)
	}()
	return ci
}

// cancelClipboardImageOnUI is a nil-safe, idempotent UI-thread helper shared
// with M1.6c-2: removes ci from a.clipboard.activeImages then calls ci.Cancel().
func (a *App) cancelClipboardImageOnUI(ci *clipboardImage) {
	if ci == nil {
		return
	}
	if a != nil {
		delete(a.clipboard.activeImages, ci)
	}
	ci.Cancel()
}

// decodeClipboardImage decodes contract-MIME images ("image/png", "image/tiff",
// "image/bmp", "image/jpeg") with DecodeConfig pre-checks (max 8192 per side,
// 32_000_000 pixels, 64 MiB raw bytes) and panic recovery.
// Shared with M1.6c-2 OnExternalDrop.
func decodeClipboardImage(data []byte, mimeType string) (image.Image, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty clipboard image payload", ErrInvalidInput)
	}
	if len(data) > platform.MaxClipboardImageBytes {
		return nil, ErrDataTooLarge
	}
	var (
		decodeCfg func(io.Reader) (image.Config, error)
		decodeImg func(io.Reader) (image.Image, error)
	)
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		decodeCfg, decodeImg = png.DecodeConfig, png.Decode
	case "image/jpeg":
		decodeCfg, decodeImg = jpeg.DecodeConfig, jpeg.Decode
	case "image/bmp":
		decodeCfg, decodeImg = bmp.DecodeConfig, bmp.Decode
	case "image/tiff":
		decodeCfg, decodeImg = tiff.DecodeConfig, tiff.Decode
	default:
		return nil, fmt.Errorf("%w: unsupported clipboard image MIME %q", ErrUnsupported, mimeType)
	}
	return decodeClipboardImageWith(data, decodeCfg, decodeImg)
}

func decodeClipboardImageWith(
	data []byte,
	decodeCfg func(io.Reader) (image.Config, error),
	decodeImg func(io.Reader) (image.Image, error),
) (img image.Image, err error) {
	defer func() {
		if r := recover(); r != nil {
			img = nil
			err = fmt.Errorf("core: clipboard image decode panic: %v", r)
		}
	}()
	cfg, cfgErr := decodeCfg(bytes.NewReader(data))
	if cfgErr != nil {
		return nil, cfgErr
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("%w: empty decoded image dimensions %dx%d", ErrInvalidInput, cfg.Width, cfg.Height)
	}
	if cfg.Width > maxPackageImageDim || cfg.Height > maxPackageImageDim || cfg.Width > maxPackageImagePixels/cfg.Height {
		return nil, fmt.Errorf("%w: decoded image dimensions %dx%d exceed limit", ErrDataTooLarge, cfg.Width, cfg.Height)
	}
	return decodeImg(bytes.NewReader(data))
}

type clipChangeSub struct {
	id uint64
	fn func(DataFormat)
}

type clipboardReadOp struct {
	id              uint64
	app             *App
	win             *Window
	ownerNodeID     NodeID
	slot            *componentSlot
	ctx             context.Context
	want            DataFormat
	appDone         func(DataPackage, error)
	cxDone          func(*Cx, DataPackage, error)
	settled         atomic.Bool
	platDoneOnce    atomic.Bool
	pendingReleased atomic.Bool
	stopWatchMu     sync.Mutex
	stopWatch       func() bool
}

func (op *clipboardReadOp) releasePending() {
	if op == nil || !op.pendingReleased.CompareAndSwap(false, true) {
		return
	}
	if op.win != nil {
		op.win.async.pending.Add(-1)
	} else if op.app != nil {
		op.app.clipboard.pendingReads.Add(-1)
	}
	if op.app != nil {
		op.app.signalExtWake()
	}
}

func (op *clipboardReadOp) setStopWatch(stop func() bool) {
	op.stopWatchMu.Lock()
	if op.settled.Load() {
		op.stopWatchMu.Unlock()
		if stop != nil {
			stop()
		}
		return
	}
	op.stopWatch = stop
	op.stopWatchMu.Unlock()
}

func (op *clipboardReadOp) stopCtxWatch() {
	op.stopWatchMu.Lock()
	stop := op.stopWatch
	op.stopWatch = nil
	op.stopWatchMu.Unlock()
	if stop != nil {
		stop()
	}
}

func (op *clipboardReadOp) abortLifecycle() {
	if op == nil {
		return
	}
	op.settled.CompareAndSwap(false, true)
	op.stopCtxWatch()
	op.releasePending()
}

func (op *clipboardReadOp) unregisterOnUI() {
	if op.win != nil {
		delete(op.win.async.clipReads, op.id)
		return
	}
	if op.app != nil {
		delete(op.app.clipboard.appReads, op.id)
	}
}

func (op *clipboardReadOp) postResult(tok *inboundOwnership[DataPackage], err error) {
	postWithOwnership(
		op.app,
		op.win,
		tok,
		closeDataPackageIgnoredErr,
		func(t *inboundOwnership[DataPackage]) {
			op.finishUI(t, err)
		},
		op.releasePending,
	)
}

func (op *clipboardReadOp) postError(err error) {
	tok := newInboundOwnership(DataPackage{})
	defer tok.releaseWith(closeDataPackageIgnoredErr)
	op.postResult(tok, err)
}

func dataPackageFromClipboardData(d platform.ClipboardData, want DataFormat) DataPackage {
	var pkg DataPackage
	pkg.Sensitive = d.Sensitive
	if want&DataFormatText != 0 && (d.HasText || d.Text != "") {
		pkg.Text = d.Text
		pkg.hasText = true
	}
	if want&DataFormatHTML != 0 {
		pkg.HTML = d.HTML
	}
	if want&DataFormatURLs != 0 && len(d.URLs) > 0 {
		pkg.URLs = slices.Clone(d.URLs)
	}
	if want&DataFormatFiles != 0 && len(d.Files) > 0 {
		files := make([]FileHandle, 0, len(d.Files))
		for _, p := range d.Files {
			if p == "" {
				continue
			}
			files = append(files, LocalFile(p))
		}
		if len(files) > 0 {
			pkg.Files = files
		}
	}
	if want&DataFormatCustom != 0 && len(d.Custom) > 0 {
		pkg.Custom = cloneNonEmptyCustomMap(d.Custom)
	}
	return pkg
}

func (op *clipboardReadOp) deliverDecodedImage(tok *inboundOwnership[DataPackage], img image.Image) {
	if op.settled.Load() {
		return
	}
	pkg, ok := tok.handOff(nil)
	if !ok {
		return
	}
	pkg.Image = img
	imgTok := newInboundOwnership(pkg)
	defer imgTok.releaseWith(closeDataPackageIgnoredErr)
	op.postResult(imgTok, nil)
}

func (op *clipboardReadOp) decodeImageAndDeliver(tok *inboundOwnership[DataPackage], imgBytes []byte, imgType string) {
	defer tok.releaseWith(closeDataPackageIgnoredErr)
	if op.settled.Load() {
		return
	}
	img, decErr := decodeClipboardImage(imgBytes, imgType)
	if decErr != nil {
		tok.releaseWith(closeDataPackageIgnoredErr)
		op.postError(decErr)
		return
	}
	op.deliverDecodedImage(tok, img)
}

func (op *clipboardReadOp) onPlatformReadResult(d platform.ClipboardData, err error) {
	if !op.platDoneOnce.CompareAndSwap(false, true) || op.settled.Load() {
		return
	}
	if err != nil {
		op.postError(err)
		return
	}
	if valErr := validateReadableDataPackage(d); valErr != nil {
		op.postError(valErr)
		return
	}
	pkg := dataPackageFromClipboardData(d, op.want)
	// Branch BEFORE creating ownership tokens so the decode goroutine holds
	// exclusive release responsibility without any outer defer closing files early.
	if op.want&DataFormatImage != 0 && len(d.ImageBytes) > 0 {
		tok := newInboundOwnership(pkg)
		imgBytes := slices.Clone(d.ImageBytes)
		imgType := d.ImageType
		go op.decodeImageAndDeliver(tok, imgBytes, imgType)
		return
	}
	tok := newInboundOwnership(pkg)
	defer tok.releaseWith(closeDataPackageIgnoredErr)
	op.postResult(tok, nil)
}

func (op *clipboardReadOp) finishUI(tok *inboundOwnership[DataPackage], err error) {
	defer op.releasePending()
	op.unregisterOnUI()
	if !op.settled.CompareAndSwap(false, true) {
		tok.releaseQueuedWith(closeDataPackageIgnoredErr)
		return
	}
	op.stopCtxWatch()
	if op.ctx != nil && op.ctx.Err() != nil {
		err = ErrCanceled
	}
	if !op.app.canAcceptWindow() || !op.app.admitUserCallback() || (op.win != nil && op.win.isAsyncUnavailable()) || (op.slot != nil && op.slot.dead.Load()) {
		tok.releaseQueuedWith(closeDataPackageIgnoredErr)
		return
	}
	var cbCx *Cx
	if op.cxDone != nil {
		var ok bool
		cbCx, ok = op.win.buildAsyncCallbackCx(op.slot, op.ownerNodeID)
		if !ok {
			tok.releaseQueuedWith(closeDataPackageIgnoredErr)
			return
		}
	}
	if err != nil {
		tok.releaseQueuedWith(closeDataPackageIgnoredErr)
		if op.cxDone != nil {
			op.cxDone(cbCx, DataPackage{}, err)
			return
		}
		if op.appDone != nil {
			op.appDone(DataPackage{}, err)
		}
		return
	}
	pkg, _ := tok.handOff(cloneDataPackageShell)
	if op.cxDone != nil {
		op.cxDone(cbCx, pkg, nil)
		return
	}
	if op.appDone != nil {
		op.appDone(pkg, nil)
	}
}

type appClipboardState struct {
	mem             *memClipboard
	last            clipboardSnapshot
	hasLast         bool
	lastPendingImg  *clipboardImage
	activeImages    map[*clipboardImage]struct{}
	appReads        map[uint64]*clipboardReadOp
	nextReadID      uint64
	pendingReads    atomic.Int64
	changeSubs      []clipChangeSub
	nextChangeSubID uint64
	watcherAttached bool
}

func (c *appClipboardState) clearLast() {
	c.last = clipboardSnapshot{}
	c.hasLast = false
	c.lastPendingImg = nil
}

func (c *appClipboardState) canServeLastFastPath(want DataFormat) bool {
	if !c.hasLast {
		return false
	}
	if want&DataFormatImage != 0 && c.lastPendingImg != nil {
		ci := c.lastPendingImg
		select {
		case <-ci.done:
			return ci.state.Load() == uint32(clipImageDone) && ci.err == nil
		default:
			return false
		}
	}
	return true
}

func (c *appClipboardState) ensureMem(a *App) *memClipboard {
	if c.mem == nil {
		c.mem = &memClipboard{
			writeHandler: a.onAsyncClipboardWriteResult,
		}
	}
	return c.mem
}

func (c *appClipboardState) closeAll(a *App) {
	if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
		if c.watcherAttached {
			if w, ok := plat.(platform.ClipboardWatcher); ok {
				w.WatchClipboard(nil)
			}
		}
		if ffiOutboundAllowed() {
			if ac, ok := plat.(platform.AsyncClipboard); ok {
				ac.SetClipboardWriteHandler(nil)
			}
		}
	}
	c.watcherAttached = false
	for ci := range c.activeImages {
		ci.Cancel()
	}
	clear(c.activeImages)
	c.activeImages = nil
	for _, op := range c.appReads {
		if op != nil {
			op.abortLifecycle()
		}
	}
	clear(c.appReads)
	c.appReads = nil
	c.changeSubs = nil
	c.clearLast()
	if c.mem != nil {
		c.mem.reset()
	}
}

func (a *App) isAsyncClipboardBackend() bool {
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return false
	case outboundHeadless:
		return a.clipboard.mem != nil && a.clipboard.mem.asyncMode
	default:
		_, ok := plat.(platform.AsyncClipboard)
		return ok
	}
}

func (a *App) onPlatformClipboardChanged() {
	if !a.admitUserCallback() || !a.canAcceptWindow() {
		return
	}
	if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
		if cb, ok := plat.(platform.Clipboard); ok {
			owns := cb.OwnsClipboard()
			if !ffiOutboundAllowed() {
				return
			}
			if !owns {
				a.clipboard.clearLast()
			}
		}
	}
	if !a.admitUserCallback() {
		return
	}
	a.notifyClipboardChange()
}

func (a *App) onAsyncClipboardWriteResult(res platform.ClipboardWriteResult) {
	if !a.admitUserCallback() || !a.canAcceptWindow() {
		return
	}
	if res.Err != nil {
		a.recordAppError(res.Err)
		return
	}
	a.notifyClipboardChange()
}

func (a *App) hasActiveChangeSub(id uint64) bool {
	for _, sub := range a.clipboard.changeSubs {
		if sub.id == id {
			return true
		}
	}
	return false
}

func (a *App) notifyClipboardChange() {
	if !a.admitUserCallback() || !a.canAcceptWindow() || len(a.clipboard.changeSubs) == 0 {
		return
	}
	tok := pushActiveUIApp(a)
	defer popActiveUIApp(tok)
	formats := a.queryClipboardFormatsRaw()
	if !a.admitUserCallback() {
		return
	}
	snapshot := slices.Clone(a.clipboard.changeSubs)
	a.runHostCallbackScope(func() {
		for _, sub := range snapshot {
			if !a.admitUserCallback() || !a.canAcceptWindow() {
				return
			}
			if !a.hasActiveChangeSub(sub.id) {
				continue
			}
			sub.fn(formats)
		}
	})
}

func (a *App) queryClipboardFormatsRaw() DataFormat {
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return 0
	case outboundHeadless:
		if a.clipboard.mem == nil {
			return 0
		}
		return a.clipboard.mem.confirmed.formats()
	case outboundNative:
	}
	if cb, ok := plat.(platform.Clipboard); ok {
		formats := DataFormat(cb.ClipboardFormats())
		if !ffiOutboundAllowed() {
			return 0
		}
		return formats
	}
	// Plain-text fallback platforms cannot probe formats without reading content.
	return 0
}

func (a *App) writeClipboardInternal(pkg DataPackage) error {
	if !a.canAcceptWindow() {
		return ErrUnavailable
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit == outboundAborted {
		return ErrUnavailable
	}
	prep, err := prepareDataPackage(pkg)
	if !ffiOutboundAllowed() {
		return nil
	}
	if err != nil {
		return err
	}
	// 1. Headless mode: sole authority is memClipboard (0 writes to last).
	if permit == outboundHeadless {
		fileEntries, err := extractMemFileEntries(prep.files)
		if err != nil {
			return err
		}
		snap := snapshotFromPrepared(prep, fileEntries)
		settledSync, err := a.clipboard.ensureMem(a).write(snap)
		if err != nil {
			return err
		}
		if settledSync {
			a.notifyClipboardChange()
		}
		return nil
	}
	// 2. Native rich clipboard backend.
	if cb, ok := plat.(platform.Clipboard); ok {
		_, isAsync := plat.(platform.AsyncClipboard)
		return a.writeNativeRichClipboard(cb, isAsync, prep)
	}
	// 3. Plain-text fallback platform: reject non-text formats, never write last.
	if prep.formats != DataFormatText {
		return ErrUnsupported
	}
	plat.WriteClipboard(prep.text)
	if !ffiOutboundAllowed() {
		return nil
	}
	a.notifyClipboardChange()
	return nil
}

func (a *App) writeNativeRichClipboard(cb platform.Clipboard, isAsync bool, prep preparedDataPackage) error {
	// Plain-text fast path is strictly forbidden when Sensitive == true.
	if prep.formats == DataFormatText && !prep.sensitive {
		if err := cb.WriteClipboardText(prep.text); err != nil {
			if !ffiOutboundAllowed() {
				return nil
			}
			return err
		}
		if !ffiOutboundAllowed() {
			return nil
		}
		if !isAsync {
			a.clipboard.last = clipboardSnapshot{text: prep.text, hasText: true}
			a.clipboard.hasLast = true
			a.clipboard.lastPendingImg = nil
			a.notifyClipboardChange()
		}
		return nil
	}
	paths, fileEntries, err := extractPlatformFilePaths(prep.files)
	if !ffiOutboundAllowed() {
		return nil
	}
	if err != nil {
		return err
	}
	var ci *clipboardImage
	if prep.image != nil {
		ci = encodeClipboardImage(a, prep.image)
	}
	cd := platform.ClipboardData{
		Text:      prep.text,
		HasText:   prep.hasText,
		HTML:      prep.html,
		Image:     ci,
		URLs:      prep.urls,
		Files:     paths,
		Custom:    prep.custom,
		Sensitive: prep.sensitive,
	}
	if err := cb.WriteClipboardData(cd); err != nil {
		if !ffiOutboundAllowed() {
			return nil
		}
		a.cancelClipboardImageOnUI(ci)
		return err
	}
	if !ffiOutboundAllowed() {
		return nil
	}
	if !isAsync {
		a.clipboard.last = snapshotFromPrepared(prep, fileEntries)
		a.clipboard.hasLast = true
		a.clipboard.lastPendingImg = ci
		a.notifyClipboardChange()
	}
	return nil
}

func (a *App) writeClipboardTextInternal(text string) error {
	return a.writeClipboardInternal(TextPackage(text))
}

func (a *App) clearClipboardInternal() error {
	if !a.canAcceptWindow() {
		return ErrUnavailable
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return ErrUnavailable
	case outboundHeadless:
		settledSync, err := a.clipboard.ensureMem(a).clear()
		if err != nil {
			return err
		}
		if settledSync {
			a.notifyClipboardChange()
		}
		return nil
	case outboundNative:
	}
	if cb, ok := plat.(platform.Clipboard); ok {
		_, isAsync := plat.(platform.AsyncClipboard)
		if err := cb.ClearClipboard(); err != nil {
			if !ffiOutboundAllowed() {
				return nil
			}
			return err
		}
		if !ffiOutboundAllowed() {
			return nil
		}
		if !isAsync {
			a.clipboard.clearLast()
			a.notifyClipboardChange()
		}
		return nil
	}
	plat.WriteClipboard("")
	if !ffiOutboundAllowed() {
		return nil
	}
	a.notifyClipboardChange()
	return nil
}

func (a *App) startClipboardRead(op *clipboardReadOp) {
	if !ffiOutboundAllowed() {
		return
	}
	a.clipboard.nextReadID++
	op.id = a.clipboard.nextReadID
	if op.win != nil {
		if op.win.async.clipReads == nil {
			op.win.async.clipReads = make(map[uint64]*clipboardReadOp)
		}
		op.win.async.clipReads[op.id] = op
		op.win.async.pending.Add(1)
	} else {
		if a.clipboard.appReads == nil {
			a.clipboard.appReads = make(map[uint64]*clipboardReadOp)
		}
		a.clipboard.appReads[op.id] = op
		a.clipboard.pendingReads.Add(1)
	}

	if op.ctx.Err() != nil {
		op.postError(ErrCanceled)
		return
	}
	stop := context.AfterFunc(op.ctx, func() {
		if !op.settled.Load() {
			op.postError(ErrCanceled)
		}
	})
	op.setStopWatch(stop)

	if op.want == 0 {
		tok := newInboundOwnership(DataPackage{})
		defer tok.releaseWith(closeDataPackageIgnoredErr)
		op.postResult(tok, nil)
		return
	}

	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		op.abortLifecycle()
		return
	case outboundHeadless:
		// 1. Headless mode: sole authority is memClipboard (0 reads from last).
		pkg := a.clipboard.ensureMem(a).confirmed.toDataPackage(op.want)
		tok := newInboundOwnership(pkg)
		defer tok.releaseWith(closeDataPackageIgnoredErr)
		op.postResult(tok, nil)
		return
	case outboundNative:
	}

	// 2. Native rich clipboard backend.
	if cb, ok := plat.(platform.Clipboard); ok {
		_, isAsync := plat.(platform.AsyncClipboard)
		if !isAsync {
			if !ffiOutboundAllowed() {
				op.abortLifecycle()
				return
			}
			owned := cb.OwnsClipboard()
			if !ffiOutboundAllowed() {
				op.abortLifecycle()
				return
			}
			if owned && a.clipboard.canServeLastFastPath(op.want) {
				pkg := a.clipboard.last.toDataPackage(op.want)
				tok := newInboundOwnership(pkg)
				defer tok.releaseWith(closeDataPackageIgnoredErr)
				op.postResult(tok, nil)
				return
			}
		}
		if !ffiOutboundAllowed() {
			op.abortLifecycle()
			return
		}
		cb.ReadClipboardData(platform.ClipboardFormat(op.want), op.onPlatformReadResult)
		return
	}

	// 3. Plain-text fallback platform: skip ReadClipboard when text is not requested.
	if op.want&DataFormatText == 0 {
		op.postError(ErrUnsupported)
		return
	}
	text, ok := plat.ReadClipboard()
	if !ffiOutboundAllowed() {
		op.abortLifecycle()
		return
	}
	if len(text) > platform.MaxDataPackageBytes {
		op.postError(ErrDataTooLarge)
		return
	}
	pkg := DataPackage{
		Text:    text,
		hasText: ok || text != "",
	}
	tok := newInboundOwnership(pkg)
	defer tok.releaseWith(closeDataPackageIgnoredErr)
	op.postResult(tok, nil)
}

func (a *App) newClipboardReadOpForWindow(
	w *Window,
	ownerNodeID NodeID,
	slot *componentSlot,
	ctx context.Context,
	want DataFormat,
	done func(DataPackage, error),
) *clipboardReadOp {
	if a == nil || w == nil || done == nil || !a.canAcceptWindow() || w.isAsyncUnavailable() {
		return nil
	}
	if ctx == nil {
		ctx = w.async.ensureCtx()
	}
	return &clipboardReadOp{
		app:         a,
		win:         w,
		ownerNodeID: ownerNodeID,
		slot:        slot,
		ctx:         ctx,
		want:        want,
		appDone:     done,
	}
}

func (a *App) readClipboardForWindow(
	w *Window,
	ownerNodeID NodeID,
	slot *componentSlot,
	ctx context.Context,
	want DataFormat,
	done func(DataPackage, error),
) {
	if op := a.newClipboardReadOpForWindow(w, ownerNodeID, slot, ctx, want, done); op != nil {
		a.startClipboardRead(op)
	}
}

// WriteClipboard writes pkg to the clipboard. Callers retain ownership of any
// FileHandle passed in pkg.Files (the framework never closes caller handles).
func (a *App) WriteClipboard(pkg DataPackage) error {
	if a == nil {
		return ErrUnavailable
	}
	checkWindowRunAllowed(a, nil, "App.WriteClipboard")
	return a.writeClipboardInternal(pkg)
}

// ClearClipboard clears the clipboard contents.
func (a *App) ClearClipboard() error {
	if a == nil {
		return ErrUnavailable
	}
	checkWindowRunAllowed(a, nil, "App.ClearClipboard")
	return a.clearClipboardInternal()
}

// ClipboardFormats reports which formats are currently available on the
// clipboard without reading its payload.
func (a *App) ClipboardFormats() DataFormat {
	if a == nil {
		return 0
	}
	checkPeekAllowed(a, "App.ClipboardFormats")
	if a.isVerifyReadOnly() || !a.canAcceptWindow() {
		return 0
	}
	return a.queryClipboardFormatsRaw()
}

// OwnsClipboard reports whether the clipboard still holds what this application
// last wrote without reading clipboard contents.
func (a *App) OwnsClipboard() bool {
	if a == nil {
		return false
	}
	checkPeekAllowed(a, "App.OwnsClipboard")
	if a.isVerifyReadOnly() || !a.canAcceptWindow() {
		return false
	}
	plat, permit := a.acquirePlatformOutbound()
	switch permit {
	case outboundAborted:
		return false
	case outboundHeadless:
		return a.clipboard.mem != nil && a.clipboard.mem.owned
	case outboundNative:
	}
	if cb, ok := plat.(platform.Clipboard); ok {
		owned := cb.OwnsClipboard()
		if !ffiOutboundAllowed() {
			return false
		}
		return owned
	}
	return false
}

// ReadClipboard asynchronously reads the requested formats from the clipboard
// and invokes done on the UI thread with an owned DataPackage (callers must
// call pkg.Close() if Files are present).
func (a *App) ReadClipboard(ctx context.Context, want DataFormat, done func(DataPackage, error)) {
	if a == nil {
		return
	}
	checkWindowRunAllowed(a, nil, "App.ReadClipboard")
	if done == nil || !a.canAcceptWindow() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	op := &clipboardReadOp{
		app:     a,
		ctx:     ctx,
		want:    want,
		appDone: done,
	}
	a.startClipboardRead(op)
}

func (a *App) ensureClipboardWatcherAttached() {
	if a.clipboard.watcherAttached || len(a.clipboard.changeSubs) == 0 {
		return
	}
	plat, permit := a.acquirePlatformOutbound()
	if permit != outboundNative {
		return
	}
	w, ok := plat.(platform.ClipboardWatcher)
	if !ok {
		return
	}
	a.clipboard.watcherAttached = true
	w.WatchClipboard(a.onPlatformClipboardChanged)
	if !ffiOutboundAllowed() {
		return
	}
	if a.plat != plat {
		w.WatchClipboard(nil)
		return
	}
	if !a.canAcceptWindow() || len(a.clipboard.changeSubs) == 0 {
		a.clipboard.watcherAttached = false
		w.WatchClipboard(nil)
	}
}

// OnClipboardChange subscribes to clipboard format-change notifications on the
// UI thread. It inspects formats without reading clipboard content.
func (a *App) OnClipboardChange(fn func(DataFormat)) (unsubscribe func()) {
	if a == nil {
		return func() {}
	}
	checkWriteAllowed(a, "App.OnClipboardChange")
	if fn == nil || !a.canAcceptWindow() {
		return func() {}
	}
	a.clipboard.nextChangeSubID++
	id := a.clipboard.nextChangeSubID
	a.clipboard.changeSubs = append(a.clipboard.changeSubs, clipChangeSub{id: id, fn: fn})
	a.ensureClipboardWatcherAttached()
	var unsubOnce sync.Once
	return func() {
		checkWriteAllowed(a, "App.OnClipboardChange.unsubscribe")
		unsubOnce.Do(func() {
			if !a.canAcceptWindow() {
				return
			}
			for i, sub := range a.clipboard.changeSubs {
				if sub.id == id {
					a.clipboard.changeSubs = slices.Delete(a.clipboard.changeSubs, i, i+1)
					break
				}
			}
			if len(a.clipboard.changeSubs) == 0 && a.clipboard.watcherAttached {
				a.clipboard.watcherAttached = false
				if plat, permit := a.acquirePlatformOutbound(); permit == outboundNative {
					if w, ok := plat.(platform.ClipboardWatcher); ok {
						w.WatchClipboard(nil)
					}
				}
			}
		})
	}
}

func resolveCxClipboardAppAndPipe(cx *Cx) (*App, *framePipeline) {
	if cx == nil {
		return nil, nil
	}
	app := cx.app
	var p *framePipeline
	if cx.win != nil {
		if app == nil {
			app = cx.win.app
		}
		p = cx.win.pipeline
	}
	return app, p
}

func isLiveClipboardCx(cx *Cx, app *App) bool {
	return cx != nil && cx.offline == nil && app != nil
}

func canPeekClipboardCx(cx *Cx, app *App) bool {
	return isLiveClipboardCx(cx, app) && !app.isVerifyReadOnly() && app.canAcceptWindow()
}

// WriteClipboard writes pkg to the clipboard from a live component/event Cx.
// Offline contexts fail with ErrUnavailable after phase validation.
func (cx *Cx) WriteClipboard(pkg DataPackage) error {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.WriteClipboard")
	if !isLiveClipboardCx(cx, app) {
		return ErrUnavailable
	}
	return app.writeClipboardInternal(pkg)
}

// ClearClipboard clears the clipboard from a live component/event Cx.
// Offline contexts fail with ErrUnavailable after phase validation.
func (cx *Cx) ClearClipboard() error {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.ClearClipboard")
	if !isLiveClipboardCx(cx, app) {
		return ErrUnavailable
	}
	return app.clearClipboardInternal()
}

// ClipboardFormats reports available clipboard formats without reading content.
// Offline contexts return 0 after Peek phase validation.
func (cx *Cx) ClipboardFormats() DataFormat {
	app, _ := resolveCxClipboardAppAndPipe(cx)
	checkPeekAllowed(app, "Cx.ClipboardFormats")
	if !canPeekClipboardCx(cx, app) {
		return 0
	}
	return app.queryClipboardFormatsRaw()
}

// OwnsClipboard reports whether this application owns the current clipboard.
// Offline contexts return false after Peek phase validation.
func (cx *Cx) OwnsClipboard() bool {
	app, _ := resolveCxClipboardAppAndPipe(cx)
	checkPeekAllowed(app, "Cx.OwnsClipboard")
	if !canPeekClipboardCx(cx, app) {
		return false
	}
	return app.OwnsClipboard()
}

// ReadClipboard asynchronously reads the requested clipboard formats scoped to
// cx's owning component/window. If the owning component or window unmounts
// before completion, the read is canceled automatically and done is not called.
func (cx *Cx) ReadClipboard(ctx context.Context, want DataFormat, done func(*Cx, DataPackage, error)) {
	app, p := resolveCxClipboardAppAndPipe(cx)
	checkWindowRunAllowed(app, p, "Cx.ReadClipboard")
	if !canPeekClipboardCx(cx, app) || done == nil || cx.win == nil || cx.win.isAsyncUnavailable() {
		return
	}
	ownerNodeID, slot, ok := resolveAsyncOwner(cx, cx.win)
	if !ok {
		return
	}
	if ctx == nil {
		ctx = cx.win.async.ensureCtx()
	}
	op := &clipboardReadOp{
		app:         app,
		win:         cx.win,
		ownerNodeID: ownerNodeID,
		slot:        slot,
		ctx:         ctx,
		want:        want,
		cxDone:      done,
	}
	app.startClipboardRead(op)
}
