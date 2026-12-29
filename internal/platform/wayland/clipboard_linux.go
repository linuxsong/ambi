//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

const (
	// Synchronous reads leave room in the UI's 250 ms progress budget.
	clipboardSyncReadWait  = 100 * time.Millisecond
	clipboardTextReadWait  = time.Second
	clipboardImageReadWait = 3 * time.Second
	clipboardSendWait      = 5 * time.Second
)

var (
	errClipboardSerial                    = errors.New("wayland: clipboard needs keyboard focus and a fresh input serial")
	_                  platform.Clipboard = (*Platform)(nil)
)

type clipboardState struct {
	dataDeviceManager      uintptr
	clipboardSource        *selectionSource
	clipboardSends         sync.WaitGroup
	clipboardReadFiles     map[*os.File]struct{} // UI thread only
	clipboardReads         sync.WaitGroup
	readCtx                context.Context
	readCancel             context.CancelFunc
	portalFileTransferHook func(ctx context.Context, key string) ([]string, bool, error)
}

func (p *Platform) clipboardReadContext() context.Context {
	if p.readCtx == nil {
		p.readCtx, p.readCancel = context.WithCancel(context.Background())
	}
	return p.readCtx
}

type seatClipboard struct {
	dataDevice uintptr
	clearSync  uintptr
	usedSerial uint64
	offers     map[uintptr]*selectionOffer
	selection  *selectionOffer
	drag       seatDragState
}

type selectionOffer struct {
	proxy            uintptr
	types            map[string]string // lower-case MIME to its wire spelling
	sourceActions    uint32
	hasSourceActions bool
	action           uint32
	destroyed        bool
}

func (o *selectionOffer) preferred(types []string) string {
	if o == nil {
		return ""
	}
	return preferredFromTypes(o.types, types)
}

type selectionSource struct {
	seat    *inputSeat
	proxy   uintptr
	data    platform.ClipboardData
	hasText bool

	mu      sync.Mutex
	waiting int
	retired bool
}

func (s *inputSeat) bindDataDevice() {
	if s.p.dataDeviceManager == 0 || s.dataDevice != 0 {
		return
	}
	s.dataDevice = s.p.create(s.p.dataDeviceManager, 1, "wl_data_device", 0, s.proxy)
	s.offers = make(map[uintptr]*selectionOffer)
	s.p.listen(s.dataDevice, s.dataDeviceEvent)
}

func (s *inputSeat) dataDeviceEvent(op uint32, a []uintptr) {
	switch op {
	case 0: // data_offer
		proxy := a[0]
		offer := &selectionOffer{proxy: proxy, types: make(map[string]string)}
		if s.offers == nil {
			s.offers = make(map[uintptr]*selectionOffer)
		}
		s.offers[proxy] = offer
		if s.p.proxies == nil {
			s.p.proxies = make(map[uintptr]struct{})
		}
		s.p.proxies[proxy] = struct{}{}
		s.p.listen(proxy, func(op uint32, args []uintptr) {
			switch op {
			case 0: // offer
				typ := nativeString(args[0])
				offer.types[strings.ToLower(typ)] = typ
			case 1: // source_actions (v3)
				offer.hasSourceActions = true
				offer.sourceActions = uint32(args[0])
				if s.drag.offer == offer {
					s.evaluateDragMove()
				}
			case 2: // action (v3)
				offer.action = uint32(args[0])
			}
		})
	case 1: // enter (drag-and-drop)
		s.dragEnter(uint32(a[0]), a[1], inputFixed(a[2]), inputFixed(a[3]), a[4])
	case 2: // leave
		s.dragLeave()
	case 3: // motion
		s.dragMotion(inputFixed(a[1]), inputFixed(a[2]))
	case 4: // drop
		s.dragDrop()
	case 5: // selection
		s.dropSelection()
		s.selection = s.offers[a[0]]
		delete(s.offers, a[0])
	}
}

func (s *inputSeat) dropSelection() {
	if s.selection != nil {
		s.selection.destroyed = true
		s.p.release(s.selection.proxy, 2)
		s.selection = nil
	}
}

func (s *inputSeat) closeDataDevice() {
	if s.dataDevice == 0 {
		return
	}
	if source := s.p.clipboardSource; source != nil && source.seat == s {
		s.p.dropClipboardSource(source)
	}
	s.dropDrag()
	s.dropSelection()
	s.p.destroy(s.clearSync)
	s.clearSync = 0
	for proxy, offer := range s.offers {
		if offer != nil {
			offer.destroyed = true
		}
		s.p.release(proxy, 2)
	}
	s.offers = nil
	if s.p.client != nil && s.p.client.version != nil && !s.p.skipNativeCleanup() && s.p.client.version(s.dataDevice) >= 2 {
		s.p.release(s.dataDevice, 2)
	} else {
		s.p.destroy(s.dataDevice)
	}
	s.dataDevice = 0
}

func (p *Platform) clipboardSeat() *inputSeat {
	var best *inputSeat
	for _, s := range p.input.seats {
		if s.dataDevice != 0 && s.focused != nil && !s.focused.hidden && !s.focused.closed &&
			(best == nil || s.serial.order > best.serial.order) {
			best = s
		}
	}
	return best
}

func (p *Platform) clipboardOffer() *selectionOffer {
	if seat := p.clipboardSeat(); seat != nil && seat.clearSync == 0 {
		return seat.selection
	}
	return nil
}

// WriteClipboard implements platform.Platform. A write without current
// keyboard focus or a valid input serial is ignored.
func (p *Platform) WriteClipboard(text string) {
	_ = p.WriteClipboardText(text)
}

// WriteClipboardText writes text, including an empty string, when the seat
// can set the selection.
func (p *Platform) WriteClipboardText(text string) error {
	return p.writeSelection(platform.ClipboardData{Text: text}, true)
}

// WriteClipboardData implements platform.Clipboard. An unfocused seat or
// missing or already-used serial returns an error and preserves the selection.
// A nil error means the request was queued. The compositor owns arbitration.
func (p *Platform) WriteClipboardData(d platform.ClipboardData) error {
	return p.writeSelection(d, d.HasText || d.Text != "")
}

func (p *Platform) clipboardWriteSeat() (*inputSeat, error) {
	if p.dataDeviceManager == 0 {
		return nil, platform.ErrUnsupported
	}
	seat := p.clipboardSeat()
	if seat == nil || seat.serial.order <= seat.usedSerial {
		return nil, errClipboardSerial
	}
	return seat, nil
}

func (p *Platform) writeSelection(d platform.ClipboardData, hasText bool) error {
	if err := platform.ValidateClipboardData(d); err != nil {
		return err
	}
	seat, err := p.clipboardWriteSeat()
	if err != nil {
		return err
	}
	stored := d
	stored.URLs = slices.Clone(d.URLs)
	stored.Files = slices.Clone(d.Files)
	stored.Custom = platform.CloneCustomMap(d.Custom)
	source := &selectionSource{seat: seat, data: stored, hasText: hasText}
	source.proxy = p.create(p.dataDeviceManager, 0, "wl_data_source", 0)
	if source.proxy == 0 {
		return p.err
	}
	p.listen(source.proxy, func(op uint32, a []uintptr) {
		switch op {
		case 1: // send
			p.sendClipboard(source, nativeString(a[0]), int(int32(a[1])))
		case 2: // cancelled
			p.dropClipboardSource(source)
		}
	})
	if hasText {
		p.sendString(source.proxy, 0, clipboardTextUTF8)
		p.sendString(source.proxy, 0, clipboardTextPlain)
	}
	if stored.HTML != "" {
		p.sendString(source.proxy, 0, clipboardHTML)
	}
	if stored.Image != nil {
		p.sendString(source.proxy, 0, clipboardPNG)
	}
	if len(stored.URLs) > 0 || len(stored.Files) > 0 {
		p.sendString(source.proxy, 0, clipboardURIList)
	}
	if len(stored.Files) > 0 {
		p.sendString(source.proxy, 0, clipboardGnomeFiles)
	}
	if len(stored.Custom) > 0 {
		for _, k := range slices.Sorted(maps.Keys(stored.Custom)) {
			p.sendString(source.proxy, 0, k)
		}
	}
	if stored.Sensitive {
		p.sendString(source.proxy, 0, clipboardSensitive)
	}
	p.send(seat.dataDevice, 1, source.proxy, uintptr(seat.serial.value))
	seat.usedSerial = seat.serial.order
	if old := p.clipboardSource; old != nil {
		p.dropClipboardSource(old)
	}
	p.clipboardSource = source
	p.flushDisplay()
	return nil
}

func (p *Platform) retireClipboardSourceLocal(source *selectionSource) {
	if p.clipboardSource == source {
		p.clipboardSource = nil
	}
	source.mu.Lock()
	source.retired = true
	if source.waiting == 0 && source.data.Image != nil {
		source.data.Image.Cancel()
	}
	source.mu.Unlock()
}

func (p *Platform) dropClipboardSource(source *selectionSource) {
	p.release(source.proxy, 1)
	source.proxy = 0
	p.retireClipboardSourceLocal(source)
}

// ClearClipboard clears the seat selection when the clipboard write
// preconditions hold. Without them it preserves the current selection.
func (p *Platform) ClearClipboard() error {
	seat, err := p.clipboardWriteSeat()
	if err != nil {
		return err
	}
	// Weston ignores a null source and can restore the cached text
	// when the active source is destroyed. Replacing it with an
	// empty source first invalidates that clipboard cache.
	empty := p.create(p.dataDeviceManager, 0, "wl_data_source", 0)
	if empty == 0 {
		return p.err
	}
	p.send(seat.dataDevice, 1, 0, uintptr(seat.serial.value))
	p.send(seat.dataDevice, 1, empty, uintptr(seat.serial.value))
	seat.usedSerial = seat.serial.order
	if source := p.clipboardSource; source != nil && source.seat == seat {
		p.dropClipboardSource(source)
	}
	p.release(empty, 1)
	p.destroy(seat.clearSync)
	seat.clearSync = p.create(p.display, 0, "wl_callback", 0)
	p.listen(seat.clearSync, func(_ uint32, _ []uintptr) {
		// Pending selection events can still refer to the old source.
		p.destroy(seat.clearSync)
		seat.clearSync = 0
	})
	p.flushDisplay()
	return nil
}

// OwnsClipboard reports ownership until the compositor cancels the source.
func (p *Platform) OwnsClipboard() bool { return p.clipboardSource != nil }

// ClipboardFormats inspects selection metadata without requesting data.
func (p *Platform) ClipboardFormats() platform.ClipboardFormat {
	if source := p.clipboardSource; source != nil {
		f := platform.ClipboardDataFormats(source.data)
		if source.hasText {
			f |= platform.ClipboardText
		}
		return f
	}
	offer := p.clipboardOffer()
	if offer == nil {
		return 0
	}
	return classifyWaylandOffer(offer.types).formats
}

// ReadClipboard returns our own text directly, or reads the focused seat's
// offer with a bounded wait. An unfocused seat cannot read a foreign offer.
func (p *Platform) ReadClipboard() (string, bool) {
	if source := p.clipboardSource; source != nil {
		return source.data.Text, source.hasText
	}
	offer := p.clipboardOffer()
	typ := offer.preferred(clipboardTextTypes[:])
	if typ == "" {
		return "", false
	}
	data, err := p.receiveClipboardLimited(offer, typ, time.Now().Add(clipboardSyncReadWait), platform.MaxDataPackageBytes)
	if err != nil {
		return "", false
	}
	text, err := clipboardText(data, typ)
	return text, err == nil
}

// ReadClipboardData requests the current selection during the call.
// Foreign transfers read their pipes in the background and post completion
// to the UI thread, including on timeout.
func (p *Platform) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	if p.dataDeviceManager == 0 {
		p.Post(func() { done(platform.ClipboardData{}, platform.ErrUnsupported) })
		return
	}
	if src := p.clipboardSource; src != nil {
		var d platform.ClipboardData
		var err error
		if want&platform.ClipboardText != 0 && src.hasText {
			d.Text = src.data.Text
			d.HasText = true
		}
		if want&platform.ClipboardHTML != 0 {
			d.HTML = src.data.HTML
		}
		if want&platform.ClipboardURLs != 0 && len(src.data.URLs) > 0 {
			d.URLs = slices.Clone(src.data.URLs)
		}
		if want&platform.ClipboardFiles != 0 && len(src.data.Files) > 0 {
			d.Files = slices.Clone(src.data.Files)
		}
		if want&platform.ClipboardCustom != 0 && len(src.data.Custom) > 0 {
			d.Custom = platform.CloneCustomMap(src.data.Custom)
		}
		if img := src.data.Image; want&platform.ClipboardImage != 0 && img != nil {
			d.ImageBytes, err = clipboardImage(img, clipboardSyncReadWait)
			if err == nil {
				d.ImageType = clipboardPNG
			}
		}
		p.Post(func() { done(d, err) })
		return
	}
	started, err := p.readOfferAsync(p.clipboardOffer(), want, clipboardTextReadWait, clipboardImageReadWait, done)
	if !started {
		p.Post(func() { done(platform.ClipboardData{}, err) })
	}
}

type clipboardRead struct {
	file     *os.File
	deadline time.Time
	limit    int
	budget   *atomic.Int64
	abort    func()
	data     []byte
	err      error
}

type customClipboardRead struct {
	mime string
	read clipboardRead
}

func (p *Platform) openClipboardRead(offer *selectionOffer, mime string, deadline time.Time) clipboardRead {
	return p.openClipboardReadLimited(offer, mime, deadline, platform.MaxDataPackageBytes)
}

func (p *Platform) openClipboardReadLimited(offer *selectionOffer, mime string, deadline time.Time, limit int) clipboardRead {
	if offer == nil || mime == "" {
		return clipboardRead{}
	}
	fd, err := p.requestClipboard(offer, mime)
	if err != nil {
		return clipboardRead{err: err}
	}
	// requestClipboard makes just the read end nonblocking so NewFile
	// registers it with the runtime poller for deadlines and cancellation.
	return clipboardRead{file: os.NewFile(uintptr(fd), "Wayland clipboard"), deadline: deadline, limit: limit}
}

func (r clipboardRead) close() {
	if r.file != nil {
		r.file.Close()
	}
}

func (r clipboardRead) read() ([]byte, error) {
	if r.file == nil {
		return nil, r.err
	}
	defer r.close()
	return readLimitedPipeBudget(r.file, r.deadline, r.limit, r.budget, r.abort)
}

func (p *Platform) retrievePortalFiles(ctx context.Context, key string) ([]string, bool, error) {
	if p.portalFileTransferHook != nil {
		return p.portalFileTransferHook(ctx, key)
	}
	if p.Services == nil {
		return nil, false, nil
	}
	return p.Services.RetrievePortalTransferFiles(ctx, key)
}

func isWaylandClipboardDataEmpty(d platform.ClipboardData) bool {
	return !d.HasText &&
		d.Text == "" &&
		d.HTML == "" &&
		len(d.ImageBytes) == 0 &&
		len(d.Files) == 0 &&
		len(d.URLs) == 0 &&
		len(d.Custom) == 0
}

func isWaylandHardError(err error) bool {
	return errors.Is(err, platform.ErrDataTooLarge) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, platform.ErrCanceled)
}

func finalizeWaylandReadErrors(d platform.ClipboardData, hardErrs, softErrs []error, allowPartial bool) error {
	if allowPartial {
		if isWaylandClipboardDataEmpty(d) {
			return errors.Join(append(hardErrs, softErrs...)...)
		}
		return nil
	}
	if len(hardErrs) > 0 {
		return errors.Join(hardErrs...)
	}
	if isWaylandClipboardDataEmpty(d) && len(softErrs) > 0 {
		return errors.Join(softErrs...)
	}
	return nil
}

func (p *Platform) readOfferAsync(offer *selectionOffer, want platform.ClipboardFormat, textWait, imageWait time.Duration, done func(platform.ClipboardData, error)) (bool, error) {
	return p.readOfferAsyncWithOptions(offer, want, textWait, imageWait, false, done)
}

// readOfferAsyncWithOptions requests matching formats on offer, drains pipes
// concurrently with streaming 16 MiB (64 MiB for images) bounds and shared
// custom-format budget, resolves Portal FileTransfer keys off the UI thread
// before touching fallback file pipes, and posts the assembled ClipboardData
// back to the UI thread.
func (p *Platform) readOfferAsyncWithOptions(offer *selectionOffer, want platform.ClipboardFormat, textWait, imageWait time.Duration, allowPartial bool, done func(platform.ClipboardData, error)) (bool, error) {
	if offer == nil || want == 0 {
		return false, nil
	}
	info := classifyWaylandOffer(offer.types)
	customOverflow := false
	customList := info.customMIMEs
	if want&platform.ClipboardCustom != 0 && len(customList) > platform.MaxCustomFormatsPerPackage {
		if !allowPartial {
			return false, platform.ErrDataTooLarge
		}
		customOverflow = true
		customList = nil
	}

	now := time.Now()
	textDeadline := now.Add(textWait)
	imageDeadline := now.Add(imageWait)
	deferSecondaryFiles := want&platform.ClipboardFiles != 0 && info.portalMIME != ""

	var textRead, htmlRead, imageRead, portalRead, uriRead, gnomeRead clipboardRead
	if want&platform.ClipboardText != 0 && info.textMIME != "" {
		textRead = p.openClipboardReadLimited(offer, info.textMIME, textDeadline, platform.MaxDataPackageBytes)
	}
	if want&platform.ClipboardHTML != 0 && info.htmlMIME != "" {
		htmlRead = p.openClipboardReadLimited(offer, info.htmlMIME, textDeadline, platform.MaxClipboardHTMLBytes)
	}
	if want&platform.ClipboardImage != 0 && info.imageMIME != "" {
		imageRead = p.openClipboardReadLimited(offer, info.imageMIME, imageDeadline, platform.MaxClipboardImageBytes)
	}
	if deferSecondaryFiles {
		portalRead = p.openClipboardReadLimited(offer, info.portalMIME, textDeadline, platform.MaxDataPackageBytes)
	} else {
		if info.uriListMIME != "" && (want&platform.ClipboardFiles != 0 || (want&platform.ClipboardURLs != 0 && info.portalMIME == "" && info.gnomeMIME == "")) {
			uriRead = p.openClipboardReadLimited(offer, info.uriListMIME, textDeadline, platform.MaxDataPackageBytes)
		}
		if want&platform.ClipboardFiles != 0 && info.gnomeMIME != "" {
			gnomeRead = p.openClipboardReadLimited(offer, info.gnomeMIME, textDeadline, platform.MaxDataPackageBytes)
		}
	}
	var customReads []customClipboardRead
	var customBudget atomic.Int64
	customBudget.Store(platform.MaxDataPackageBytes)
	var customFiles []*os.File
	if want&platform.ClipboardCustom != 0 && len(customList) > 0 {
		customReads = make([]customClipboardRead, 0, len(customList))
		for _, cm := range customList {
			r := p.openClipboardReadLimited(offer, cm, textDeadline, platform.MaxDataPackageBytes)
			r.budget = &customBudget
			if r.file != nil {
				customFiles = append(customFiles, r.file)
			}
			customReads = append(customReads, customClipboardRead{mime: cm, read: r})
		}
		if len(customFiles) > 0 {
			var abortOnce sync.Once
			abortCustom := func() {
				abortOnce.Do(func() {
					for _, f := range customFiles {
						_ = f.Close()
					}
				})
			}
			for i := range customReads {
				customReads[i].read.abort = abortCustom
			}
		}
	}

	var openFiles []*os.File
	var openHardErrs, openSoftErrs []error
	collect := func(r clipboardRead) {
		if r.file != nil {
			openFiles = append(openFiles, r.file)
		}
		if r.err != nil {
			if isWaylandHardError(r.err) {
				openHardErrs = append(openHardErrs, r.err)
			} else {
				openSoftErrs = append(openSoftErrs, r.err)
			}
		}
	}
	collect(textRead)
	collect(htmlRead)
	collect(imageRead)
	collect(portalRead)
	collect(uriRead)
	collect(gnomeRead)
	for _, cr := range customReads {
		collect(cr.read)
	}

	if len(openFiles) == 0 {
		if customOverflow {
			return false, platform.ErrDataTooLarge
		}
		return false, errors.Join(append(openHardErrs, openSoftErrs...)...)
	}
	if p.display != 0 && p.client != nil && p.client.flush != nil {
		if p.client.flush(p.display) < 0 && p.client.displayError(p.display) != 0 {
			for _, f := range openFiles {
				_ = f.Close()
			}
			return false, errors.Join(append(append(openHardErrs, openSoftErrs...), p.connectionError())...)
		}
	}

	readCtx := p.clipboardReadContext()
	if p.clipboardReadFiles == nil {
		p.clipboardReadFiles = make(map[*os.File]struct{})
	}
	for _, f := range openFiles {
		p.clipboardReadFiles[f] = struct{}{}
	}

	p.clipboardReads.Go(func() {
		// All opened pipes must drain concurrently because a writer may emit formats in any order.
		var wg sync.WaitGroup
		drain := func(r *clipboardRead) {
			if r.file == nil {
				return
			}
			wg.Go(func() {
				r.data, r.err = r.read()
			})
		}
		drain(&textRead)
		drain(&htmlRead)
		drain(&imageRead)
		drain(&portalRead)
		drain(&uriRead)
		drain(&gnomeRead)
		for i := range customReads {
			drain(&customReads[i].read)
		}
		wg.Wait()

		var d platform.ClipboardData
		hardErrs := append([]error(nil), openHardErrs...)
		softErrs := append([]error(nil), openSoftErrs...)
		recordFormatErr := func(err error) {
			if err == nil {
				return
			}
			if isWaylandHardError(err) {
				hardErrs = append(hardErrs, err)
			} else {
				softErrs = append(softErrs, err)
			}
		}
		if textRead.file != nil {
			if textRead.err != nil {
				recordFormatErr(textRead.err)
			} else if text, err := clipboardText(textRead.data, info.textMIME); err != nil {
				recordFormatErr(err)
			} else {
				d.Text = text
				d.HasText = true
			}
		}
		if htmlRead.file != nil {
			if htmlRead.err != nil {
				recordFormatErr(htmlRead.err)
			} else if html, err := platform.DecodeClipboardHTMLBytes(htmlRead.data); err != nil {
				recordFormatErr(err)
			} else {
				d.HTML = html
			}
		}
		if imageRead.file != nil {
			if imageRead.err != nil {
				recordFormatErr(imageRead.err)
			} else {
				d.ImageBytes = imageRead.data
				if len(d.ImageBytes) > 0 {
					d.ImageType = strings.ToLower(info.imageMIME)
				}
			}
		}

		if want&platform.ClipboardCustom != 0 && (len(customReads) > 0 || customOverflow) {
			budgetExceeded := customOverflow || customBudget.Load() < 0
			totalCustom := 0
			for _, cr := range customReads {
				if cr.read.err != nil {
					if errors.Is(cr.read.err, platform.ErrDataTooLarge) {
						budgetExceeded = true
					} else if !budgetExceeded {
						softErrs = append(softErrs, cr.read.err)
					}
					continue
				}
				if cr.read.file == nil || len(cr.read.data) == 0 {
					continue
				}
				totalCustom += len(cr.read.data)
				if totalCustom > platform.MaxDataPackageBytes {
					budgetExceeded = true
					break
				}
				if d.Custom == nil {
					d.Custom = make(map[string][]byte)
				}
				d.Custom[cr.mime] = cr.read.data
			}
			if budgetExceeded {
				d.Custom = nil
				hardErrs = append(hardErrs, platform.ErrDataTooLarge)
			}
		}

		var portalFiles []string
		var portalErr error
		if portalRead.file != nil {
			if portalRead.err != nil {
				portalErr = portalRead.err
			} else if key, err := linuxdesktop.ParsePortalFileTransferKey(portalRead.data); err != nil {
				portalErr = err
			} else {
				ctx, cancel := context.WithDeadline(readCtx, textDeadline.Add(4*time.Second))
				files, handled, err := p.retrievePortalFiles(ctx, key)
				cancel()
				if handled {
					if err != nil {
						portalErr = err
					} else {
						portalFiles = files
					}
				}
			}
		}

		if deferSecondaryFiles {
			if len(portalFiles) > 0 {
				d.Files = portalFiles
			} else if (info.uriListMIME != "" || info.gnomeMIME != "") && readCtx.Err() == nil && (allowPartial || len(hardErrs) == 0) {
				p.Post(func() {
					for _, f := range openFiles {
						delete(p.clipboardReadFiles, f)
					}
					p.fallbackSecondaryFiles(offer, info, want, textWait, allowPartial, d, portalErr, hardErrs, softErrs, done)
				})
				return
			} else if portalErr != nil {
				recordFormatErr(portalErr)
			}
		} else {
			uriFiles, uriURLs, uriErr, gnomeFiles, gnomeErr := parseSecondaryFilePayloads(info, want, uriRead, gnomeRead)
			applySecondaryFilePayloads(&d, info, want, uriFiles, uriURLs, uriErr, gnomeFiles, gnomeErr, recordFormatErr)
		}

		joinedErr := finalizeWaylandReadErrors(d, hardErrs, softErrs, allowPartial)
		p.Post(func() {
			for _, f := range openFiles {
				delete(p.clipboardReadFiles, f)
			}
			done(d, joinedErr)
		})
	})
	return true, nil
}

func parseSecondaryFilePayloads(info waylandOfferInfo, want platform.ClipboardFormat, uriRead, gnomeRead clipboardRead) (uriFiles, uriURLs []string, uriErr error, gnomeFiles []string, gnomeErr error) {
	if uriRead.file != nil {
		if uriRead.err != nil {
			uriErr = uriRead.err
		} else if len(uriRead.data) > 0 {
			uriFiles, uriURLs, uriErr = platform.ParseURIList(uriRead.data)
		}
	}
	if gnomeRead.file != nil && want&platform.ClipboardFiles != 0 {
		if gnomeRead.err != nil {
			gnomeErr = gnomeRead.err
		} else if len(gnomeRead.data) > 0 {
			gnomeFiles, _, gnomeErr = platform.ParseGnomeCopiedFiles(gnomeRead.data)
		}
	}
	return uriFiles, uriURLs, uriErr, gnomeFiles, gnomeErr
}

func applySecondaryFilePayloads(d *platform.ClipboardData, info waylandOfferInfo, want platform.ClipboardFormat, uriFiles, uriURLs []string, uriErr error, gnomeFiles []string, gnomeErr error, recordFormatErr func(error)) {
	if want&platform.ClipboardFiles != 0 {
		switch {
		case len(uriFiles) > 0:
			d.Files = uriFiles
		case len(gnomeFiles) > 0:
			d.Files = gnomeFiles
		default:
			recordFormatErr(uriErr)
			recordFormatErr(gnomeErr)
		}
	}
	if want&platform.ClipboardURLs != 0 && info.portalMIME == "" && info.gnomeMIME == "" {
		if len(uriURLs) > 0 {
			d.URLs = uriURLs
		} else if want&platform.ClipboardFiles == 0 {
			recordFormatErr(uriErr)
		}
	}
}

func (p *Platform) fallbackSecondaryFiles(offer *selectionOffer, info waylandOfferInfo, want platform.ClipboardFormat, textWait time.Duration, allowPartial bool, d platform.ClipboardData, portalErr error, hardErrs, softErrs []error, done func(platform.ClipboardData, error)) {
	readCtx := p.clipboardReadContext()
	if offer == nil || offer.destroyed || readCtx.Err() != nil {
		if portalErr != nil {
			if isWaylandHardError(portalErr) {
				hardErrs = append(hardErrs, portalErr)
			} else {
				softErrs = append(softErrs, portalErr)
			}
		}
		done(d, finalizeWaylandReadErrors(d, hardErrs, softErrs, allowPartial))
		return
	}

	deadline := time.Now().Add(textWait)
	var uriRead, gnomeRead clipboardRead
	if info.uriListMIME != "" {
		uriRead = p.openClipboardReadLimited(offer, info.uriListMIME, deadline, platform.MaxDataPackageBytes)
	}
	if info.gnomeMIME != "" {
		gnomeRead = p.openClipboardReadLimited(offer, info.gnomeMIME, deadline, platform.MaxDataPackageBytes)
	}

	var fallbackFiles []*os.File
	for _, r := range []clipboardRead{uriRead, gnomeRead} {
		if r.file != nil {
			fallbackFiles = append(fallbackFiles, r.file)
		}
		if r.err != nil {
			if isWaylandHardError(r.err) {
				hardErrs = append(hardErrs, r.err)
			} else {
				softErrs = append(softErrs, r.err)
			}
		}
	}
	if len(fallbackFiles) == 0 {
		if portalErr != nil {
			if isWaylandHardError(portalErr) {
				hardErrs = append(hardErrs, portalErr)
			} else {
				softErrs = append(softErrs, portalErr)
			}
		}
		done(d, finalizeWaylandReadErrors(d, hardErrs, softErrs, allowPartial))
		return
	}
	if p.display != 0 && p.client != nil && p.client.flush != nil {
		if p.client.flush(p.display) < 0 && p.client.displayError(p.display) != 0 {
			for _, f := range fallbackFiles {
				_ = f.Close()
			}
			hardErrs = append(hardErrs, p.connectionError())
			done(d, finalizeWaylandReadErrors(d, hardErrs, softErrs, allowPartial))
			return
		}
	}

	if p.clipboardReadFiles == nil {
		p.clipboardReadFiles = make(map[*os.File]struct{})
	}
	for _, f := range fallbackFiles {
		p.clipboardReadFiles[f] = struct{}{}
	}

	p.clipboardReads.Go(func() {
		var wg sync.WaitGroup
		drain := func(r *clipboardRead) {
			if r.file == nil {
				return
			}
			wg.Go(func() {
				r.data, r.err = r.read()
			})
		}
		drain(&uriRead)
		drain(&gnomeRead)
		wg.Wait()

		recordFormatErr := func(err error) {
			if err == nil {
				return
			}
			if isWaylandHardError(err) {
				hardErrs = append(hardErrs, err)
			} else {
				softErrs = append(softErrs, err)
			}
		}
		uriFiles, uriURLs, uriErr, gnomeFiles, gnomeErr := parseSecondaryFilePayloads(info, want, uriRead, gnomeRead)
		applySecondaryFilePayloads(&d, info, want, uriFiles, uriURLs, uriErr, gnomeFiles, gnomeErr, recordFormatErr)
		if len(d.Files) == 0 && portalErr != nil {
			recordFormatErr(portalErr)
		}
		joinedErr := finalizeWaylandReadErrors(d, hardErrs, softErrs, allowPartial)
		p.Post(func() {
			for _, f := range fallbackFiles {
				delete(p.clipboardReadFiles, f)
			}
			done(d, joinedErr)
		})
	})
}

func clipboardText(data []byte, mime string) (string, error) {
	return platform.DecodeClipboardTextBytes(data, strings.EqualFold(mime, "STRING"))
}

// requestClipboard hands the write end to libwayland and returns the read end.
func (p *Platform) requestClipboard(offer *selectionOffer, mime string) (int, error) {
	fds := [2]int{}
	if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
		return -1, err
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		unix.Close(fds[0])
		unix.Close(fds[1])
		return -1, err
	}
	name := append([]byte(mime), 0)
	var pin runtime.Pinner
	pin.Pin(&name[0])
	p.send(offer.proxy, 1, uintptr(unsafe.Pointer(&name[0])), uintptr(fds[1]))
	pin.Unpin()
	unix.Close(fds[1]) // libwayland retains its own descriptor until flush
	return fds[0], nil
}

func (p *Platform) receiveClipboard(offer *selectionOffer, mime string, deadline time.Time) ([]byte, error) {
	return p.receiveClipboardLimited(offer, mime, deadline, platform.MaxDataPackageBytes)
}

func (p *Platform) receiveClipboardLimited(offer *selectionOffer, mime string, deadline time.Time, limit int) ([]byte, error) {
	read := p.openClipboardReadLimited(offer, mime, deadline, limit)
	if read.file == nil {
		return nil, read.err
	}
	for p.client.flush(p.display) < 0 {
		if p.client.displayError(p.display) != 0 {
			read.close()
			return nil, p.connectionError()
		}
		if err := waitClipboardFD(int(p.client.fd(p.display)), unix.POLLOUT, deadline); err != nil {
			read.close()
			return nil, err
		}
	}
	return read.read()
}

func clipboardImage(image platform.PendingImage, wait time.Duration) ([]byte, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-image.Done():
		if data := image.PNG(); len(data) != 0 {
			return data, nil
		}
		return nil, io.ErrUnexpectedEOF
	case <-timer.C:
		return nil, os.ErrDeadlineExceeded
	}
}

func (p *Platform) sendClipboard(src *selectionSource, mime string, fd int) {
	var payload []byte
	var image platform.PendingImage
	switch {
	case mime == clipboardPNG && src.data.Image != nil:
		image = src.data.Image
		src.mu.Lock()
		src.waiting++
		src.mu.Unlock()
	case mime == clipboardSensitive && src.data.Sensitive:
		payload = []byte("secret")
	case (mime == clipboardTextUTF8 || mime == clipboardTextPlain) && src.hasText:
		payload = []byte(src.data.Text)
	case mime == clipboardHTML && src.data.HTML != "":
		payload = []byte(src.data.HTML)
	case mime == clipboardURIList && (len(src.data.URLs) > 0 || len(src.data.Files) > 0):
		payload = platform.FormatURIList(src.data.URLs, src.data.Files)
	case mime == clipboardGnomeFiles && len(src.data.Files) > 0:
		payload = platform.FormatGnomeCopiedFiles(src.data.Files)
	default:
		if b, ok := src.data.Custom[mime]; ok {
			payload = b
		} else {
			found := false
			for k, b := range src.data.Custom {
				if strings.EqualFold(k, mime) {
					payload = b
					found = true
					break
				}
			}
			if !found {
				unix.Close(fd)
				return
			}
		}
	}
	p.clipboardSends.Add(1)
	go func() {
		defer p.clipboardSends.Done()
		defer unix.Close(fd)
		if image == nil {
			writeClipboardPipe(fd, payload)
			return
		}
		data, err := clipboardImage(image, platform.ClipboardQuitWait)
		src.mu.Lock()
		src.waiting--
		if src.retired && src.waiting == 0 {
			image.Cancel()
		}
		src.mu.Unlock()
		if err == nil {
			writeClipboardPipe(fd, data)
		}
	}()
}

func writeClipboardPipe(fd int, data []byte) {
	if unix.SetNonblock(fd, true) != nil {
		return
	}
	deadline := time.Now().Add(clipboardSendWait)
	for len(data) != 0 && time.Now().Before(deadline) {
		n, err := unix.Write(fd, data)
		switch err {
		case nil:
			data = data[n:]
		case unix.EAGAIN:
			if waitClipboardFD(fd, unix.POLLOUT, deadline) != nil {
				return
			}
		case unix.EINTR:
		default: // Includes EPIPE when the reader has closed its end.
			return
		}
	}
}

func waitClipboardFD(fd int, events int16, deadline time.Time) error {
	fds := []unix.PollFd{{Fd: int32(fd), Events: events}}
	for time.Now().Before(deadline) {
		timeout := unix.NsecToTimespec(int64(max(0, time.Until(deadline))))
		n, err := unix.Ppoll(fds, &timeout, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if n != 0 {
			return nil // Read or write returns EOF or the specific error.
		}
		break
	}
	return os.ErrDeadlineExceeded
}

func (p *Platform) finishClipboard() {
	skipNative := p.skipNativeCleanup()
	// Cancel active Portal FileTransfer requests first so blocking DBus calls
	// unwind immediately alongside pipe closure.
	if p.readCancel != nil {
		p.readCancel()
	}
	// No more UI callbacks will run. Close the pipes, which wakes pending
	// reads, and join their workers before taking down the connection.
	for file := range p.clipboardReadFiles {
		file.Close()
	}
	p.clipboardReads.Wait()
	p.clipboardReadFiles = nil
	if p.dataDeviceManager == 0 {
		return
	}
	if source := p.clipboardSource; source != nil {
		if skipNative {
			p.retireClipboardSourceLocal(source)
		} else {
			p.dropClipboardSource(source)
		}
	}
	if skipNative {
		return
	}
	done := make(chan struct{})
	go func() {
		p.clipboardSends.Wait()
		close(done)
	}()
	timer := time.NewTimer(platform.ClipboardQuitWait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
