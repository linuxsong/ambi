package win32

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/linuxsong/ambi/internal/platform"
)

// The clipboard (ADR-019 §3.10, ADR-024 §5.5, ADR-083 §4.2): the helper window
// owns it. Text, rich formats, custom MIME formats, and sensitive markers are
// written in one transaction; an image is declared with delayed rendering
// ("PNG" and CF_DIBV5), encoded in the background and set when a reader asks
// for it or at quit.

var _ platform.Clipboard = (*plat)(nil)

var (
	gdi32 = windows.NewLazySystemDLL("gdi32.dll")

	procEnumClipboardFormats        = user32.NewProc("EnumClipboardFormats")
	procGetClipboardFormatNameW     = user32.NewProc("GetClipboardFormatNameW")
	procGetClipboardOwner           = user32.NewProc("GetClipboardOwner")
	procGetUpdatedClipboardFormats  = user32.NewProc("GetUpdatedClipboardFormats")
	procMsgWaitForMultipleObjectsEx = user32.NewProc("MsgWaitForMultipleObjectsEx")
	procRegisterClipboardFormatW    = user32.NewProc("RegisterClipboardFormatW")

	procCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	procDeleteDC           = gdi32.NewProc("DeleteDC")
	procDeleteObject       = gdi32.NewProc("DeleteObject")
	procGdiFlush           = gdi32.NewProc("GdiFlush")
	procSelectObject       = gdi32.NewProc("SelectObject")
	procSetDIBitsToDevice  = gdi32.NewProc("SetDIBitsToDevice")

	// clipboardProcs are resolved by New. procGetUpdatedClipboardFormats is
	// optional (Vista+) and probed dynamically on use.
	clipboardProcs = []*windows.LazyProc{
		procEnumClipboardFormats, procGetClipboardFormatNameW, procGetClipboardOwner,
		procMsgWaitForMultipleObjectsEx, procRegisterClipboardFormatW,
		procCreateCompatibleDC, procCreateDIBSection, procDeleteDC, procDeleteObject, procGdiFlush,
		procSelectObject, procSetDIBitsToDevice,
	}
)

const (
	wmRenderFormat     = 0x0305
	wmRenderAllFormats = 0x0306
	wmDestroyClipboard = 0x0307

	cfBitmap = 2
	cfDIB    = 8
	cfDIBV5  = 17

	qsSendMessage           = 0x0040
	pmQSSendMessage         = qsSendMessage << 16
	dibRGBColors            = 0
	errorInsufficientBuffer = 122
	maxClipboardFormatEnum  = 4096

	// clipboardOpenAttempts and clipboardOpenWait bound how long opening
	// the clipboard waits for another program to close it.
	clipboardOpenAttempts = 20
	clipboardOpenWait     = 5 // milliseconds
	// clipboardWithdrawAttempts and clipboardWithdrawRetry bound how often
	// an image whose encoding failed is withdrawn again while the
	// clipboard is busy; then its formats stay declared without data.
	clipboardWithdrawAttempts = 40
	clipboardWithdrawRetry    = 50 * time.Millisecond
)

var (
	errClipboardBusy     = errors.New("win32: clipboard is in use by another program")
	errClipboardNotReady = errors.New("win32: clipboard used before Run")
	errClipboardWrite    = errors.New("win32: clipboard write failed")
)

type winClipboardFormats struct {
	png     uint32
	html    uint32
	urlW    uint32
	url     uint32
	uriList uint32
	exclude uint32
	history uint32
	cloud   uint32
}

func registerClipboardFormat(name string) uint32 {
	if name == "" {
		return 0
	}
	return uint32(call(procRegisterClipboardFormatW, uintptr(unsafe.Pointer(utf16Ptr(name)))))
}

func (f *winClipboardFormats) ensure() {
	if f.png != 0 {
		return
	}
	f.png = registerClipboardFormat("PNG")
	f.html = registerClipboardFormat("HTML Format")
	f.urlW = registerClipboardFormat("UniformResourceLocatorW")
	f.url = registerClipboardFormat("UniformResourceLocator")
	f.uriList = registerClipboardFormat("text/uri-list")
	f.exclude = registerClipboardFormat("ExcludeClipboardContentFromMonitorProcessing")
	f.history = registerClipboardFormat("CanIncludeInClipboardHistory")
	f.cloud = registerClipboardFormat("CanUploadToCloudClipboard")
}

// clipboardState is what this app last wrote to the clipboard. UI thread
// only.
type clipboardState struct {
	owned        bool // the helper window owns what this app wrote
	republishing bool // true during declareClipboard's EmptyClipboard call
	// seq identifies a write; it changes when the content is replaced.
	seq uint64

	// Written content, written again without the image when it cannot be
	// provided.
	text      string
	hasText   bool // WriteClipboard("") offers empty text
	html      string
	urls      []string
	files     []string
	custom    map[string][]byte
	sensitive bool
	// image is declared and not yet set in full.
	image *delayedImage

	winClipboardFormats
	// Backwards-compatible aliases kept in sync for tests.
	formatPNG, formatExclude, formatHistory, formatCloud uint32
	knownCustomIDs                                       map[uint32]string
}

// delayedImage is an image declared on the clipboard without data.
type delayedImage struct {
	src   platform.PendingImage
	ready chan struct{} // closed once png and dib are set
	png   []byte        // nil when encoding was canceled
	// withDIB reports that CF_DIBV5 is declared: src has pixels.
	withDIB bool
	dib     []byte
	// pending lists the declared formats not yet set.
	pending []uint32
	// withdrawals counts attempts to withdraw the image that found the
	// clipboard busy.
	withdrawals int
}

// drop forgets the content this app wrote. An image still encoding is
// canceled: nobody waits for it, since requests wait on the UI thread.
func (c *clipboardState) drop() {
	if c.image != nil {
		c.image.src.Cancel()
		c.image = nil
	}
	c.text = ""
	c.hasText = false
	c.sensitive = false
	c.html = ""
	c.urls = nil
	c.files = nil
	c.custom = nil
	c.owned = false
	c.seq++
}

func (c *clipboardState) registerFormats() {
	c.winClipboardFormats.ensure()
	c.formatPNG = c.winClipboardFormats.png
	c.formatExclude = c.winClipboardFormats.exclude
	c.formatHistory = c.winClipboardFormats.history
	c.formatCloud = c.winClipboardFormats.cloud
}

// currentClipboard reports whether the clipboard still holds what this app
// wrote.
// The owner is compared rather than the sequence number, which changes
// when formats are rendered.
func (p *plat) currentClipboard() bool {
	return p.clip.owned && call(procGetClipboardOwner) == p.helper
}

// openClipboard opens the clipboard for the helper window.
func (p *plat) openClipboard() bool { return p.openClipboardFor(p.helper) }

// openClipboardFor opens the clipboard for owner, retrying for a moment
// while another program has it open. That program may be waiting in
// GetClipboardData for this thread to render a format (WM_RENDERFORMAT),
// so sent messages are answered while waiting; posted messages and input
// are not (ADR-024 §3.5).
func (p *plat) openClipboardFor(owner uintptr) bool {
	for i := range clipboardOpenAttempts {
		if call(procOpenClipboard, owner) != 0 {
			return true
		}
		if i < clipboardOpenAttempts-1 {
			call(procMsgWaitForMultipleObjectsEx, 0, 0, clipboardOpenWait, qsSendMessage, 0)
			var m msg
			peekMessage(&m, 0, 0, 0, pmNoRemove|pmQSSendMessage)
		}
	}
	return false
}

// WriteClipboard implements platform.Platform with CF_UNICODETEXT and
// CRLF line breaks.
func (p *plat) WriteClipboard(text string) {
	_ = p.WriteClipboardText(text)
}

// WriteClipboardText writes CF_UNICODETEXT, including empty text.
func (p *plat) WriteClipboardText(text string) error {
	return p.writeClipboard(platform.ClipboardData{Text: text}, true)
}

// WriteClipboardData implements platform.Clipboard.
func (p *plat) WriteClipboardData(d platform.ClipboardData) error {
	return p.writeClipboard(d, d.HasText || d.Text != "")
}

func (p *plat) writeClipboard(d platform.ClipboardData, hasText bool) error {
	// Without an owner window EmptyClipboard leaves no owner,
	// SetClipboardData fails and formats cannot be delayed.
	if p.helper == 0 {
		return errClipboardNotReady
	}
	if err := platform.ValidateClipboardData(d); err != nil {
		return err
	}
	encoded, err := encodeWinClipboardPayloads(d)
	if err != nil {
		return err
	}
	if !p.openClipboard() {
		return errClipboardBusy
	}
	defer call(procCloseClipboard)
	if call(procEmptyClipboard) == 0 {
		return errClipboardWrite
	}
	c := &p.clip
	// Only discard the previous write after Windows accepts the replacement.
	c.drop()
	c.registerFormats()
	c.text, c.hasText, c.sensitive = d.Text, hasText, d.Sensitive
	c.html = d.HTML
	c.urls = slices.Clone(d.URLs)
	c.files = slices.Clone(d.Files)
	c.custom = platform.CloneCustomMap(d.Custom)
	var img *delayedImage
	if d.Image != nil {
		img = &delayedImage{src: d.Image, ready: make(chan struct{}), pending: []uint32{c.formatPNG}}
		if img.withDIB = d.Image.Image() != nil; img.withDIB {
			img.pending = append(img.pending, cfDIBV5)
		}
	}
	if !p.publishClipboard(img, &encoded) {
		c.drop()
		return errClipboardWrite
	}
	if img != nil {
		seq := c.seq
		go func() {
			png := img.src.PNG()
			var dib []byte
			if len(png) > 0 && img.withDIB {
				dib = dibV5(img.src.Image())
			}
			img.png, img.dib = png, dib
			close(img.ready)
			p.Post(func() { p.clipboardImageDone(seq) })
		}()
	}
	return nil
}

type winEncodedPayloads struct {
	html    []byte
	urlW    []byte
	uriList []byte
	hdrop   []byte
}

func encodeWinClipboardPayloads(d platform.ClipboardData) (winEncodedPayloads, error) {
	var out winEncodedPayloads
	if d.HTML != "" {
		b, err := encodeCFHTML(d.HTML)
		if err != nil {
			return out, err
		}
		out.html = b
	}
	if len(d.Files) > 0 {
		b := encodeHDROP(d.Files)
		if len(b) > maxHDROPBytes {
			return out, platform.ErrDataTooLarge
		}
		out.hdrop = b
	}
	if len(d.URLs) > 0 {
		uriList := platform.FormatURIList(d.URLs, nil)
		if len(uriList) > platform.MaxDataPackageBytes {
			return out, platform.ErrDataTooLarge
		}
		out.uriList = uriList
		for _, raw := range d.URLs {
			clean := strings.TrimSpace(stripNUL(raw))
			if clean == "" {
				continue
			}
			u, err := windows.UTF16FromString(clean)
			if err != nil {
				return out, err
			}
			b := unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2)
			if len(b) > platform.MaxDataPackageBytes {
				return out, platform.ErrDataTooLarge
			}
			out.urlW = append([]byte(nil), b...)
			break
		}
	}
	return out, nil
}

// declareClipboard empties the clipboard, open for the helper window, and
// puts the content of p.clip on it: text and markers at once, the formats
// of img without data.
func (p *plat) declareClipboard(img *delayedImage) bool {
	p.clip.republishing = true
	emptied := call(procEmptyClipboard) != 0
	p.clip.republishing = false
	return emptied && p.publishClipboard(img, nil)
}

func (p *plat) publishClipboard(img *delayedImage, pre *winEncodedPayloads) bool {
	c := &p.clip
	c.owned, c.image = true, img
	var encoded winEncodedPayloads
	if pre != nil {
		encoded = *pre
	} else {
		var err error
		encoded, err = encodeWinClipboardPayloads(platform.ClipboardData{
			HTML:  c.html,
			URLs:  c.urls,
			Files: c.files,
		})
		if err != nil {
			return false
		}
	}
	abortPartial := func() bool {
		// Undo any partial SetClipboardData entries from this open transaction.
		call(procEmptyClipboard)
		return false
	}
	if c.hasText {
		u, err := windows.UTF16FromString(stripNUL(toCRLF(c.text)))
		if err != nil || !setClipboardBytes(cfUnicodeText, unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2)) {
			return abortPartial()
		}
	}
	if len(encoded.html) > 0 && !setClipboardBytes(c.winClipboardFormats.html, encoded.html) {
		return abortPartial()
	}
	if len(encoded.urlW) > 0 && !setClipboardBytes(c.winClipboardFormats.urlW, encoded.urlW) {
		return abortPartial()
	}
	if len(encoded.uriList) > 0 && !setClipboardBytes(c.winClipboardFormats.uriList, encoded.uriList) {
		return abortPartial()
	}
	if len(encoded.hdrop) > 0 && !setClipboardBytes(cfHDrop, encoded.hdrop) {
		return abortPartial()
	}
	if len(c.custom) > 0 {
		if c.knownCustomIDs == nil {
			c.knownCustomIDs = make(map[uint32]string)
		}
		for _, k := range slices.Sorted(maps.Keys(c.custom)) {
			id := registerClipboardFormat(k)
			if id == 0 || !setClipboardBytes(id, c.custom[k]) {
				return abortPartial()
			}
			c.knownCustomIDs[id] = k
		}
	}
	if c.sensitive {
		// Windows clipboard history and cloud sync, and monitors that
		// follow the convention, skip the content.
		zero := []byte{0, 0, 0, 0}
		for _, f := range []uint32{c.formatExclude, c.formatHistory, c.formatCloud} {
			if !setClipboardBytes(f, zero) {
				return abortPartial()
			}
		}
	}
	if img != nil {
		for _, f := range img.pending {
			call(procSetClipboardData, uintptr(f), 0)
		}
	}
	return true
}

// setClipboardBytes sets format to a copy of b on the open clipboard.
func setClipboardBytes(format uint32, b []byte) bool {
	h := call(procGlobalAlloc, ghnd, uintptr(max(len(b), 1)))
	if h == 0 {
		return false
	}
	ptr := call(procGlobalLock, h)
	if ptr == 0 {
		call(procGlobalFree, h)
		return false
	}
	copy(unsafe.Slice((*byte)(addrPointer(ptr)), len(b)), b)
	call(procGlobalUnlock, h)
	if call(procSetClipboardData, uintptr(format), h) == 0 {
		call(procGlobalFree, h)
		return false
	}
	return true
}

// setImageFormat sets a pending format of the image on the clipboard,
// which is open or being read. Once no format is pending the image is
// forgotten.
func (c *clipboardState) setImageFormat(format uint32) {
	img := c.image
	data := img.png
	if format == cfDIBV5 {
		data = img.dib
	}
	if len(data) > 0 {
		setClipboardBytes(format, data)
	}
	for i, f := range img.pending {
		if f == format {
			img.pending = append(img.pending[:i], img.pending[i+1:]...)
			break
		}
	}
	if len(img.pending) == 0 {
		c.image = nil
	}
}

// renderClipboardFormat answers WM_RENDERFORMAT, which a reader in this
// process or another sends while it has the clipboard open. It waits for
// encoding to end. The clipboard must not be opened here.
func (p *plat) renderClipboardFormat(format uint32) {
	c := &p.clip
	img := c.image
	if img == nil {
		return
	}
	for _, f := range img.pending {
		if f == format {
			<-img.ready
			c.setImageFormat(format)
			return
		}
	}
}

// clipboardImageDone runs once the encoding of write seq has ended. An
// encoded image stays declared: setting it now would notify clipboard
// listeners a second time, and clipboard history could keep two entries
// (ADR-024 §5.5). Without a PNG the image is withdrawn, unless the content
// was replaced.
func (p *plat) clipboardImageDone(seq uint64) {
	c := &p.clip
	img := c.image
	if c.seq != seq || img == nil || len(img.png) > 0 {
		return
	}
	if !p.currentClipboard() {
		c.drop()
		return
	}
	if call(procOpenClipboard, p.helper) == 0 {
		// A reader has the clipboard open. Try again later.
		if img.withdrawals++; img.withdrawals < clipboardWithdrawAttempts {
			time.AfterFunc(clipboardWithdrawRetry, func() { p.Post(func() { p.clipboardImageDone(seq) }) })
		}
		return
	}
	defer call(procCloseClipboard)
	p.fillClipboardImage()
}

// fillClipboardImage sets the formats of the encoded image still pending
// on the clipboard, open for the helper window, or withdraws the image
// when encoding was canceled.
func (p *plat) fillClipboardImage() {
	c := &p.clip
	img := c.image
	if !p.currentClipboard() {
		c.drop()
		return
	}
	if len(img.png) == 0 {
		c.image = nil
		img.src.Cancel()
		if !p.declareClipboard(nil) {
			c.drop()
		}
		return
	}
	for len(img.pending) > 0 && c.image == img {
		c.setImageFormat(img.pending[0])
	}
}

// flushClipboard runs before the helper window is destroyed, also as the
// answer to WM_RENDERALLFORMATS. The clipboard outlives the process, but
// declared formats would be removed with their owner, so this waits at
// most platform.ClipboardQuitWait for encoding to end and sets the image;
// otherwise it withdraws the image.
func (p *plat) flushClipboard() {
	c := &p.clip
	img := c.image
	if img == nil {
		return
	}
	timeout := time.NewTimer(platform.ClipboardQuitWait)
	select {
	case <-img.ready:
	case <-timeout.C:
		img.src.Cancel()
	}
	timeout.Stop()
	if !p.openClipboard() {
		// The system removes the formats still declared when the helper
		// window is destroyed.
		if c.image == img {
			c.image = nil
			img.src.Cancel()
		}
		return
	}
	defer call(procCloseClipboard)
	if c.image != img {
		return // rendered while waiting to open the clipboard
	}
	select {
	case <-img.ready:
		p.fillClipboardImage()
	default:
		// Still encoding: offer the rest without the image.
		c.image = nil
		if !p.currentClipboard() || !p.declareClipboard(nil) {
			c.drop()
		}
	}
}

// ReadClipboard implements platform.Platform. CRLF line breaks are left
// to the ui runtime, which normalizes pasted text.
func (p *plat) ReadClipboard() (string, bool) {
	if p.helper == 0 || call(procIsClipboardFormatAvailable, cfUnicodeText) == 0 || !p.openClipboard() {
		return "", false
	}
	defer call(procCloseClipboard)
	s, ok, err := readClipboardTextLimited()
	if err != nil {
		return "", false
	}
	return s, ok
}

func readClipboardTextLimited() (string, bool, error) {
	h := call(procGetClipboardData, cfUnicodeText)
	if h == 0 {
		return "", false, nil
	}
	size := call(procGlobalSize, h)
	if size > uintptr(platform.MaxDataPackageBytes*2+2+4096) {
		return "", true, platform.ErrDataTooLarge
	}
	ptr := call(procGlobalLock, h)
	if ptr == 0 {
		return "", false, nil
	}
	defer call(procGlobalUnlock, h)
	n := size / 2
	s := windows.UTF16ToString(unsafe.Slice((*uint16)(addrPointer(ptr)), n))
	if len(s) > platform.MaxDataPackageBytes {
		return "", true, platform.ErrDataTooLarge
	}
	return s, true, nil
}

// ClipboardFormats implements platform.Clipboard without opening the
// clipboard. The system synthesizes CF_DIB from CF_BITMAP and CF_DIBV5.
func (p *plat) ClipboardFormats() platform.ClipboardFormat {
	p.clip.registerFormats()
	if ids, ok := updatedClipboardFormats(); ok {
		return classifyWinClipboardFormats(ids, &p.clip.winClipboardFormats)
	}
	var f platform.ClipboardFormat
	if call(procIsClipboardFormatAvailable, cfUnicodeText) != 0 {
		f |= platform.ClipboardText
	}
	if call(procIsClipboardFormatAvailable, uintptr(p.clip.winClipboardFormats.html)) != 0 {
		f |= platform.ClipboardHTML
	}
	if call(procIsClipboardFormatAvailable, uintptr(p.clip.formatPNG)) != 0 ||
		call(procIsClipboardFormatAvailable, cfDIB) != 0 {
		f |= platform.ClipboardImage
	}
	if call(procIsClipboardFormatAvailable, uintptr(p.clip.winClipboardFormats.urlW)) != 0 ||
		call(procIsClipboardFormatAvailable, uintptr(p.clip.winClipboardFormats.url)) != 0 {
		f |= platform.ClipboardURLs
	}
	if call(procIsClipboardFormatAvailable, uintptr(p.clip.winClipboardFormats.uriList)) != 0 {
		f |= platform.ClipboardURLs | platform.ClipboardFiles
	}
	if call(procIsClipboardFormatAvailable, cfHDrop) != 0 {
		f |= platform.ClipboardFiles
	}
	for id := range p.clip.knownCustomIDs {
		if call(procIsClipboardFormatAvailable, uintptr(id)) != 0 {
			f |= platform.ClipboardCustom
			break
		}
	}
	return f
}

func updatedClipboardFormats() ([]uint32, bool) {
	if err := procGetUpdatedClipboardFormats.Find(); err != nil {
		return nil, false
	}
	var stack [64]uint32
	var out uint32
	r1, _, lastErr := procGetUpdatedClipboardFormats.Call(
		uintptr(unsafe.Pointer(&stack[0])),
		uintptr(len(stack)),
		uintptr(unsafe.Pointer(&out)),
	)
	if r1 != 0 {
		n := min(int(out), len(stack))
		return append([]uint32(nil), stack[:n]...), true
	}
	if errno, ok := lastErr.(windows.Errno); ok && errno == errorInsufficientBuffer && out > 0 {
		buf := make([]uint32, min(int(out), maxClipboardFormatEnum))
		r1, _, _ = procGetUpdatedClipboardFormats.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&out)),
		)
		if r1 != 0 {
			return buf[:min(int(out), len(buf))], true
		}
	}
	return nil, false
}

func classifyWinClipboardFormats(ids []uint32, fmts *winClipboardFormats) platform.ClipboardFormat {
	var f platform.ClipboardFormat
	for _, id := range ids {
		switch id {
		case cfUnicodeText:
			f |= platform.ClipboardText
		case fmts.html:
			f |= platform.ClipboardHTML
		case fmts.png, cfDIB, cfDIBV5, cfBitmap:
			f |= platform.ClipboardImage
		case fmts.urlW, fmts.url:
			f |= platform.ClipboardURLs
		case fmts.uriList:
			f |= platform.ClipboardURLs | platform.ClipboardFiles
		case cfHDrop:
			f |= platform.ClipboardFiles
		default:
			if _, ok := winCustomFormatName(id); ok {
				f |= platform.ClipboardCustom
			}
		}
	}
	return f
}

var winBuiltinRegisteredFormats = map[string]struct{}{
	"png":                     {},
	"html format":             {},
	"uniformresourcelocator":  {},
	"uniformresourcelocatorw": {},
	"text/uri-list":           {},
	"excludeclipboardcontentfrommonitorprocessing": {},
	"canincludeinclipboardhistory":                 {},
	"canuploadtocloudclipboard":                    {},
	"preferred dropeffect":                         {},
	"performed dropeffect":                         {},
	"logical performed dropeffect":                 {},
	"paste succeeded":                              {},
	"dragimagebits":                                {},
	"dragcontext":                                  {},
	"dragwindow":                                   {},
	"dragsourcehelperflags":                        {},
	"isshowinglayered":                             {},
	"usingdefaultdragimage":                        {},
	"computeddragimage":                            {},
	"disabledragtext":                              {},
	"filename":                                     {},
	"filenamew":                                    {},
	"filegroupdescriptor":                          {},
	"filegroupdescriptorw":                         {},
	"filecontents":                                 {},
	"dataobjectattributes":                         {},
	"dataobjectattributesrequiringelevation":       {},
	"inshelldragloop":                              {},
	"dropdescription":                              {},
	"targetclsid":                                  {},
	"asyncflag":                                    {},
	"untrusteddragdrop":                            {},
	"dataobject":                                   {},
	"enterprisedataprotectionid":                   {},
	"chromium/x-renderer-taint":                    {},
	"chromium/x-internal-source-rfh-token":         {},
	"mssourceurl":                                  {},
	"fileattributes":                               {},
	"shell idlist array":                           {},
}

func clipboardFormatName(id uint32) string {
	if id < 0xC000 || id > 0xFFFF {
		return ""
	}
	var buf [256]uint16
	n := call(procGetClipboardFormatNameW, uintptr(id), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:min(int(n), len(buf))])
}

func winCustomFormatName(id uint32) (string, bool) {
	name := clipboardFormatName(id)
	if name == "" {
		return "", false
	}
	if _, skip := winBuiltinRegisteredFormats[strings.ToLower(name)]; skip {
		return "", false
	}
	if err := platform.ValidateCustomKey(name); err != nil {
		return "", false
	}
	return name, true
}

// ReadClipboardData implements platform.Clipboard. An image this app
// declared is waited for (WM_RENDERFORMAT). Images are read as "PNG",
// otherwise as the DIB the writer put on the clipboard, converted to a
// 32-bit BMP.
func (p *plat) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	d, err := p.readClipboardData(want)
	if done != nil {
		p.Post(func() { done(d, err) })
	}
}

func (p *plat) readClipboardData(want platform.ClipboardFormat) (platform.ClipboardData, error) {
	var d platform.ClipboardData
	if p.helper == 0 {
		return d, errClipboardNotReady
	}
	p.clip.registerFormats()
	if !p.openClipboard() {
		return d, errClipboardBusy
	}
	defer call(procCloseClipboard)
	fmts := &p.clip.winClipboardFormats

	if want&platform.ClipboardText != 0 {
		text, hasText, err := readClipboardTextLimited()
		if err != nil {
			return d, err
		}
		d.Text = text
		d.HasText = hasText
	}
	if want&platform.ClipboardHTML != 0 {
		b, hasData, err := clipboardBytesLimited(fmts.html, platform.MaxDataPackageBytes+maxCFHTMLEnvelope)
		if err != nil {
			return d, err
		}
		if hasData && len(b) > 0 {
			html, err := parseCFHTML(b)
			if err != nil {
				return d, err
			}
			d.HTML = html
		}
	}
	if want&platform.ClipboardFiles != 0 {
		b, hasData, err := clipboardBytesLimited(cfHDrop, maxHDROPBytes)
		if err != nil {
			return d, err
		}
		if hasData && len(b) > 0 {
			files, err := parseHDROP(b)
			if err != nil {
				return d, err
			}
			d.Files = files
		}
	}
	if want&(platform.ClipboardURLs|platform.ClipboardFiles) != 0 {
		b, hasData, err := clipboardBytesLimited(fmts.uriList, platform.MaxDataPackageBytes)
		if err != nil {
			return d, err
		}
		if hasData && len(b) > 0 {
			uriFiles, uriURLs, err := platform.ParseURIList(b)
			if err != nil {
				return d, err
			}
			if want&platform.ClipboardURLs != 0 && len(uriURLs) > 0 {
				d.URLs = uriURLs
			}
			if want&platform.ClipboardFiles != 0 && len(d.Files) == 0 && len(uriFiles) > 0 {
				d.Files = uriFiles
			}
		}
		if want&platform.ClipboardURLs != 0 && len(d.URLs) == 0 {
			if u, err := readClipboardURL(fmts.urlW, true); err != nil {
				return d, err
			} else if u != "" {
				d.URLs = []string{u}
			} else if u, err := readClipboardURL(fmts.url, false); err != nil {
				return d, err
			} else if u != "" {
				d.URLs = []string{u}
			}
		}
	}
	if want&platform.ClipboardCustom != 0 {
		totalCustom := 0
		for f := call(procEnumClipboardFormats, 0); f != 0; f = call(procEnumClipboardFormats, f) {
			name, ok := winCustomFormatName(uint32(f))
			if !ok {
				continue
			}
			if len(d.Custom) >= platform.MaxCustomFormatsPerPackage {
				return d, platform.ErrDataTooLarge
			}
			remaining := platform.MaxDataPackageBytes - totalCustom
			b, hasData, err := clipboardBytesLimited(uint32(f), remaining)
			if err != nil {
				return d, err
			}
			if !hasData || len(b) == 0 {
				continue
			}
			totalCustom += len(b)
			if d.Custom == nil {
				d.Custom = make(map[string][]byte)
			}
			d.Custom[name] = b
		}
	}
	if want&platform.ClipboardImage == 0 {
		return d, nil
	}
	if b, _, err := clipboardBytesLimited(p.clip.formatPNG, platform.MaxClipboardImageBytes); err != nil {
		return d, err
	} else if len(b) > 0 {
		d.ImageBytes, d.ImageType = b, "image/png"
		return d, nil
	}
	if f := originalDIBFormat(); f != 0 {
		b, err := readClipboardDIB(f)
		if err != nil && f == cfDIBV5 && !errors.Is(err, platform.ErrDataTooLarge) && call(procIsClipboardFormatAvailable, cfDIB) != 0 {
			b, err = readClipboardDIB(cfDIB)
		}
		if err != nil {
			return d, err
		}
		if b != nil {
			d.ImageBytes, d.ImageType = b, "image/bmp"
		}
	}
	return d, nil
}

func readClipboardURL(format uint32, wide bool) (string, error) {
	maxBytes := platform.MaxDataPackageBytes
	if wide {
		maxBytes = platform.MaxDataPackageBytes*2 + 2 + 4096
	}
	b, _, err := clipboardBytesLimited(format, maxBytes)
	if err != nil || len(b) == 0 {
		return "", err
	}
	if wide {
		return decodeURLWBytesChecked(b)
	}
	return decodeURLABytesChecked(b)
}

func decodeUTF16LEBytes(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	n := len(b) / 2
	u := make([]uint16, 0, n)
	for i := 0; i+1 < len(b); i += 2 {
		c := uint16(b[i]) | uint16(b[i+1])<<8
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return windows.UTF16ToString(u)
}

func sanitizeWinURLChecked(s string) (string, error) {
	s = strings.TrimSpace(stripNUL(s))
	if len(s) > platform.MaxDataPackageBytes {
		return "", platform.ErrDataTooLarge
	}
	if s == "" {
		return "", nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return "", nil
		}
	}
	if strings.HasPrefix(strings.ToLower(s), "file:") {
		return "", nil
	}
	return s, nil
}

func decodeURLWBytesChecked(b []byte) (string, error) {
	return sanitizeWinURLChecked(decodeUTF16LEBytes(b))
}

func decodeURLABytesChecked(b []byte) (string, error) {
	for i, c := range b {
		if c == 0 {
			b = b[:i]
			break
		}
	}
	return sanitizeWinURLChecked(strings.ToValidUTF8(string(b), "\uFFFD"))
}

// clipboardBytes returns a copy of format on the open clipboard.
func clipboardBytes(format uint32) []byte {
	b, _, _ := clipboardBytesLimited(format, -1)
	return b
}

// clipboardBytesLimited returns a copy of format on the open clipboard, aborting
// before allocation if maxBytes >= 0 and GlobalSize exceeds maxBytes.
func clipboardBytesLimited(format uint32, maxBytes int) ([]byte, bool, error) {
	h := call(procGetClipboardData, uintptr(format))
	if h == 0 {
		return nil, false, nil
	}
	return readHGlobalBytesLimited(h, maxBytes)
}

func readHGlobalBytesLimited(h uintptr, maxBytes int) ([]byte, bool, error) {
	if h == 0 {
		return nil, false, nil
	}
	n := call(procGlobalSize, h)
	if n == 0 {
		return []byte{}, true, nil
	}
	if maxBytes >= 0 && n > uintptr(maxBytes) {
		return nil, true, platform.ErrDataTooLarge
	}
	ptr := call(procGlobalLock, h)
	if ptr == 0 {
		return nil, false, nil
	}
	defer call(procGlobalUnlock, h)
	return append([]byte(nil), unsafe.Slice((*byte)(addrPointer(ptr)), n)...), true, nil
}

// originalDIBFormat returns CF_DIBV5 or CF_DIB, whichever the writer put
// on the open clipboard: the system lists synthesized formats after the
// ones written, and synthesizing may lose alpha or add none. It returns 0
// without a bitmap.
func originalDIBFormat() uint32 {
	for f := call(procEnumClipboardFormats, 0); f != 0; f = call(procEnumClipboardFormats, f) {
		if f == cfDIB || f == cfDIBV5 {
			return uint32(f)
		}
	}
	return 0
}

// readClipboardDIB returns format, a DIB on the open clipboard, as a BMP
// file of 32-bit rows. 32-bit blue, green, red rows are copied, keeping
// their alpha; others are converted by GDI and opaque.
func readClipboardDIB(format uint32) ([]byte, error) {
	return dibHGlobalToBMP(call(procGetClipboardData, uintptr(format)))
}

func dibHGlobalToBMP(h uintptr) ([]byte, error) {
	if h == 0 {
		return nil, nil
	}
	n := call(procGlobalSize, h)
	if n == 0 {
		return nil, nil
	}
	if n > uintptr(platform.MaxClipboardImageBytes) {
		return nil, platform.ErrDataTooLarge
	}
	ptr := call(procGlobalLock, h)
	if ptr == 0 {
		return nil, nil
	}
	defer call(procGlobalUnlock, h)
	b := unsafe.Slice((*byte)(addrPointer(ptr)), n)
	l, err := parseDIB(b)
	if err != nil {
		return nil, err
	}
	if int64(l.width)*int64(l.height)*4+int64(fileHeaderSize+v5HeaderSize) > platform.MaxClipboardImageBytes {
		return nil, platform.ErrDataTooLarge
	}
	file, pix := newBMP(l.width, l.height)
	if l.bgra {
		l.copyBGRA(b, pix)
		return file, nil
	}
	if !drawDIB(ptr, l, pix) {
		return nil, errors.New("win32: clipboard bitmap conversion failed")
	}
	fixAlpha(pix, false)
	return file, nil
}

// bitmapInfoHeader is BITMAPINFOHEADER.
type bitmapInfoHeader struct {
	size          uint32
	width, height int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	colorsUsed    uint32
	colorsImport  uint32
}

// drawDIB converts the DIB at dib, laid out as l, to top-down 32-bit
// rows in pix with GDI, which handles every bit depth, color table and
// compression.
func drawDIB(dib uintptr, l dibLayout, pix []byte) bool {
	dc := call(procCreateCompatibleDC, 0)
	if dc == 0 {
		return false
	}
	defer call(procDeleteDC, dc)
	hdr := bitmapInfoHeader{
		size: infoHeaderSize, width: int32(l.width), height: -int32(l.height),
		planes: 1, bitCount: 32, compression: biRGB,
	}
	var bits uintptr
	bitmap := call(procCreateDIBSection, dc, uintptr(unsafe.Pointer(&hdr)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == 0 {
		return false
	}
	defer call(procDeleteObject, bitmap)
	old := call(procSelectObject, dc, bitmap)
	defer call(procSelectObject, dc, old)
	if call(procSetDIBitsToDevice, dc, 0, 0, uintptr(l.width), uintptr(l.height), 0, 0, 0, uintptr(l.height),
		dib+uintptr(l.bitsOffset), dib, dibRGBColors) == 0 {
		return false
	}
	call(procGdiFlush)
	copy(pix, unsafe.Slice((*byte)(addrPointer(bits)), len(pix)))
	return true
}

// ClearClipboard implements platform.Clipboard. It empties the clipboard
// without an owner. While another program keeps the clipboard open it
// does nothing, and OwnsClipboard still tells whether this app's content
// is there.
func (p *plat) ClearClipboard() error {
	if !p.openClipboardFor(0) {
		return errClipboardBusy
	}
	defer call(procCloseClipboard)
	if call(procEmptyClipboard) == 0 {
		return errClipboardWrite
	}
	p.clip.drop()
	return nil
}

// OwnsClipboard implements platform.Clipboard without reading the
// content.
func (p *plat) OwnsClipboard() bool {
	return p.helper != 0 && p.currentClipboard()
}
