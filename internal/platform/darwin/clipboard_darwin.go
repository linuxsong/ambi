//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"errors"
	"maps"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.Clipboard = (*app)(nil)

// Pasteboard types of the nspasteboard.org convention that ask clipboard
// history, sync and managers to skip the content.
const (
	pasteboardTypeConcealed = "org.nspasteboard.ConcealedType"
	pasteboardTypeTransient = "org.nspasteboard.TransientType"
)

// clipboardState is what this app last wrote to the pasteboard (ADR-024):
// text and markers are written at once, an image still encoding is
// promised (declared without data) and written when encoding ends or when
// someone asks for it, whichever comes first. Main-thread only.
type clipboardState struct {
	owner objc.ID // AmbiPlatformPasteboardOwner, created on the first write
	pb    objc.ID // pasteboard written to; compared, never messaged
	owned bool    // pb holds what this app wrote, as of change
	// change is pb's changeCount after the last declaration or write.
	change int64
	// seq identifies a write; it changes when the content is replaced.
	seq uint64

	// Written representations, declared again without the image when its
	// promise cannot be kept.
	text      string
	hasText   bool // WriteClipboard("") offers empty text
	html      string
	urls      []string
	files     []string
	custom    map[string][]byte
	sensitive bool
	// image is promised and not yet written: still encoding, or ended with
	// its completion not yet handled on the UI thread.
	image platform.PendingImage
}

// drop forgets the content this app wrote. An image still encoding is
// canceled: nobody waits for it, since requests wait on the UI thread.
func (c *clipboardState) drop() {
	if c.image != nil {
		c.image.Cancel()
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

// wrote records the result of writing data for a declared type: from a
// failed write on, another writer owns the pasteboard. Whether a write
// changes changeCount is not documented, so it is read again.
func (c *clipboardState) wrote(pb objc.ID, ok bool) bool {
	if ok {
		c.change = int64(send(pb, "changeCount"))
	} else {
		c.drop()
	}
	return ok
}

// current reports whether pb still holds what this app wrote.
func (c *clipboardState) current(pb objc.ID) bool {
	return c.owned && pb != 0 && pb == c.pb && int64(send(pb, "changeCount")) == c.change
}

// fillImage writes the promised image's PNG, ending the promise.
func (c *clipboardState) fillImage(pb objc.ID, png []byte) {
	c.image = nil
	c.wrote(pb, sendBool(pb, "setData:forType:", nsData(png), nsPasteboardTypePNG))
}

// readPasteboard runs read, which reads pasteboard content, in a fresh
// autorelease pool. With pasteboard privacy on, AppKit may ask the user
// first and run a nested event loop inside the read until they answer.
// Reads are made from ui callbacks, which must not be reentered, so posted
// functions and frames wait until the read returns (as on X11, whose reads
// wait for the selection events only).
func (a *app) readPasteboard(read func()) {
	a.pasteboardReads++
	defer func() {
		a.pasteboardReads--
		if a.pasteboardReads > 0 {
			return
		}
		a.mu.Lock()
		pending := len(a.queue) != 0 && !a.dead.Load()
		a.mu.Unlock()
		if pending {
			a.wake()
		}
		if a.hasPendingReclaim() && !a.dead.Load() {
			a.wakeReclaim()
		}
		for _, w := range delegateWindows {
			w.scheduleFrame()
		}
	}()
	withPool(read)
}

// ReadClipboard returns the pasteboard's string contents.
func (a *app) ReadClipboard() (string, bool) {
	assertMain("ReadClipboard")
	var s string
	var ok bool
	a.readPasteboard(func() {
		pb := a.pasteboard()
		if data := send(pb, "dataForType:", nsPasteboardTypeString); data != 0 {
			b, err := goBytesLimited(data, platform.MaxDataPackageBytes)
			if err == nil {
				s, ok = string(b), true
			}
			return
		}
		if str := send(pb, "stringForType:", nsPasteboardTypeString); str != 0 {
			if txt, err := goStringLimited(str, platform.MaxDataPackageBytes); err == nil {
				s, ok = txt, true
			}
		}
	})
	return s, ok
}

// WriteClipboard replaces the pasteboard contents with text.
func (a *app) WriteClipboard(text string) {
	_ = a.WriteClipboardText(text)
}

// WriteClipboardText writes a text representation, including empty text.
func (a *app) WriteClipboardText(text string) error {
	assertMain("WriteClipboardText")
	return a.writeClipboard(platform.ClipboardData{Text: text}, true)
}

// WriteClipboardData implements platform.Clipboard.
func (a *app) WriteClipboardData(d platform.ClipboardData) error {
	assertMain("WriteClipboardData")
	return a.writeClipboard(d, d.HasText || d.Text != "")
}

func (a *app) writeClipboard(d platform.ClipboardData, hasText bool) error {
	if err := platform.ValidateClipboardData(d); err != nil {
		return err
	}
	c := &a.clip
	c.drop()
	img := d.Image
	var png []byte
	ready := false
	if img != nil {
		select {
		case <-img.Done():
			ready = true
			if png = img.PNG(); len(png) == 0 {
				img = nil // canceled: there is no image to offer
			}
		default:
		}
	}
	withPool(func() {
		pb := a.pasteboard()
		c.text, c.hasText, c.sensitive = d.Text, hasText, d.Sensitive
		c.html = d.HTML
		c.urls = slices.Clone(d.URLs)
		c.files = slices.Clone(d.Files)
		c.custom = platform.CloneCustomMap(d.Custom)
		if !a.declareClipboard(pb, img != nil) {
			// Another writer took the pasteboard meanwhile.
			if img != nil {
				img.Cancel()
			}
			return
		}
		switch {
		case img == nil:
		case ready:
			c.fillImage(pb, png)
		default:
			c.image = img
			seq := c.seq
			go func() {
				<-img.Done()
				a.Post(func() { a.clipboardImageDone(seq) })
			}()
		}
	})
	if !c.owned {
		return errors.New("darwin: could not write to the pasteboard")
	}
	return nil
}

// declareClipboard replaces the content of pb, owned by this app, with the
// representations in a.clip: URLs/files, text, HTML, custom payloads, and
// sensitive markers are written at once, an image only declared.
func (a *app) declareClipboard(pb objc.ID, image bool) bool {
	c := &a.clip
	if c.owner == 0 {
		c.owner = send(objc.ID(clsPasteboardOwner), "new")
	}
	objs := send(class("NSMutableArray"), "array")
	for _, p := range c.files {
		if p == "" {
			continue
		}
		if u := send(class("NSURL"), "fileURLWithPath:", nsString(p)); u != 0 {
			send(objs, "addObject:", u)
		}
	}
	var fallbackURLs []string
	for _, raw := range c.urls {
		clean := strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ""))
		if clean == "" {
			continue
		}
		if u := send(class("NSURL"), "URLWithString:", nsString(clean)); u != 0 {
			send(objs, "addObject:", u)
		} else {
			fallbackURLs = append(fallbackURLs, clean)
		}
	}

	types := send(class("NSMutableArray"), "array")
	if image {
		send(types, "addObject:", nsPasteboardTypePNG)
	}
	if c.hasText {
		send(types, "addObject:", nsPasteboardTypeString)
	}
	if c.html != "" && nsPasteboardTypeHTML != 0 {
		send(types, "addObject:", nsPasteboardTypeHTML)
	}
	hasObjects := int(send(objs, "count")) > 0
	if !hasObjects && len(fallbackURLs) > 0 && nsPasteboardTypeURL != 0 {
		send(types, "addObject:", nsPasteboardTypeURL)
	}
	var sortedCustomKeys []string
	if len(c.custom) > 0 {
		sortedCustomKeys = slices.Sorted(maps.Keys(c.custom))
		for _, k := range sortedCustomKeys {
			send(types, "addObject:", nsString(k))
		}
	}
	if c.sensitive {
		send(types, "addObject:", nsString(pasteboardTypeConcealed))
		send(types, "addObject:", nsString(pasteboardTypeTransient))
	}

	// Not owned while declaring: AppKit may tell the owner, the same
	// object, that it lost the previous content.
	c.owned = false
	if hasObjects {
		send(pb, "clearContents")
		if !sendBool(pb, "writeObjects:", objs) {
			c.drop()
			return false
		}
		c.change = int64(send(pb, "changeCount"))
		c.pb, c.owned = pb, true
		if int(send(types, "count")) > 0 {
			cc := int64(send(pb, "addTypes:owner:", types, c.owner))
			if cc == 0 {
				c.drop()
				return false
			}
			c.change = cc
		}
	} else {
		cc := int64(send(pb, "declareTypes:owner:", types, c.owner))
		if cc == 0 && int(send(types, "count")) > 0 {
			c.drop()
			return false
		}
		c.change = cc
		c.pb, c.owned = pb, true
	}

	if c.hasText && !c.wrote(pb, sendBool(pb, "setString:forType:", nsString(c.text), nsPasteboardTypeString)) {
		return false
	}
	if c.html != "" && nsPasteboardTypeHTML != 0 && !c.wrote(pb, sendBool(pb, "setString:forType:", nsString(c.html), nsPasteboardTypeHTML)) {
		return false
	}
	if !hasObjects && len(fallbackURLs) > 0 && nsPasteboardTypeURL != 0 && !c.wrote(pb, sendBool(pb, "setString:forType:", nsString(fallbackURLs[0]), nsPasteboardTypeURL)) {
		return false
	}
	for _, k := range sortedCustomKeys {
		if !c.wrote(pb, sendBool(pb, "setData:forType:", nsData(c.custom[k]), nsString(k))) {
			return false
		}
	}
	if c.sensitive {
		empty := send(class("NSData"), "data")
		for _, t := range []string{pasteboardTypeConcealed, pasteboardTypeTransient} {
			if !c.wrote(pb, sendBool(pb, "setData:forType:", empty, nsString(t))) {
				return false
			}
		}
	}
	return true
}

// clipboardImageDone writes the PNG of write seq once its encoding has
// ended, unless the content was replaced or the PNG was already written.
func (a *app) clipboardImageDone(seq uint64) {
	c := &a.clip
	if c.seq != seq || c.image == nil {
		return
	}
	withPool(func() {
		pb := a.pasteboard()
		if !c.current(pb) {
			c.drop()
			return
		}
		if png := c.image.PNG(); len(png) > 0 {
			c.fillImage(pb, png)
		} else {
			a.withdrawClipboardImage(pb)
		}
	})
}

// withdrawClipboardImage declares pb again with the representations already
// written, so no promise remains that nobody keeps.
func (a *app) withdrawClipboardImage(pb objc.ID) {
	c := &a.clip
	if c.image != nil {
		c.image.Cancel()
		c.image = nil
	}
	a.declareClipboard(pb, false)
}

// provideClipboardData answers pasteboard:provideDataForType:, which AppKit
// sends on the UI thread when a reader, in this process or another, asks
// for the image before it was written. It waits for encoding to end.
func (a *app) provideClipboardData(pb, typ objc.ID) {
	c := &a.clip
	if c.image == nil || !c.current(pb) {
		return
	}
	if !sendBool(typ, "isEqualToString:", nsPasteboardTypePNG) &&
		!sendBool(typ, "isEqualToString:", nsPasteboardTypeTIFF) {
		return
	}
	if png := c.image.PNG(); len(png) > 0 {
		c.fillImage(pb, png)
	}
}

// clipboardOwnerChanged handles pasteboardChangedOwner:, always posted to
// the UI queue: while an image is promised, AppKit sends it from inside the
// call that replaced the content, and messaging the pasteboard there, even
// for changeCount, sends it again. After another writer nobody can ask for
// the promised image any more; after this app's own new write the content
// is current and kept.
func (a *app) clipboardOwnerChanged(pb objc.ID) {
	c := &a.clip
	if !c.owned || pb != c.pb {
		return // dropped meanwhile, or another pasteboard
	}
	withPool(func() {
		if !c.current(a.pasteboard()) {
			c.drop()
		}
	})
}

// flushClipboard runs before the process may exit. The pasteboard outlives
// the process, but a promised image would have nobody to provide it, so
// this waits at most platform.ClipboardQuitWait for encoding to end and
// writes the PNG; otherwise it withdraws the image. AppKit is not relied on
// to ask for promised data at termination.
func (a *app) flushClipboard() {
	c := &a.clip
	img := c.image
	if img == nil {
		return
	}
	withPool(func() {
		pb := a.pasteboard()
		if !c.current(pb) {
			c.drop()
			return
		}
		var png []byte
		timeout := time.NewTimer(platform.ClipboardQuitWait)
		select {
		case <-img.Done():
			png = img.PNG()
		case <-timeout.C:
		}
		timeout.Stop()
		switch {
		case !c.current(pb): // another writer while waiting
			c.drop()
		case len(png) > 0:
			c.fillImage(pb, png)
		default:
			a.withdrawClipboardImage(pb)
		}
	})
}

// ClipboardFormats implements platform.Clipboard. It reads only the types,
// not the content, avoiding macOS pasteboard privacy prompts.
func (a *app) ClipboardFormats() platform.ClipboardFormat {
	assertMain("ClipboardFormats")
	var f platform.ClipboardFormat
	withPool(func() {
		f = pasteboardFormatsFromTypes(send(a.pasteboard(), "types"))
	})
	return f
}

func nsArrayObjects(arr objc.ID) []objc.ID {
	if arr == 0 {
		return nil
	}
	n := int(send(arr, "count"))
	out := make([]objc.ID, n)
	for i := range out {
		out[i] = send(arr, "objectAtIndex:", uint64(i))
	}
	return out
}

func hasPasteboardType(types, target objc.ID) bool {
	return types != 0 && target != 0 && sendBool(types, "containsObject:", target)
}

func pasteboardFormatsFromTypes(types objc.ID) platform.ClipboardFormat {
	if types == 0 {
		return 0
	}
	var f platform.ClipboardFormat
	var hasPNG, hasTIFF bool
	for _, typ := range nsArrayObjects(types) {
		name := goString(typ)
		switch {
		case typ == nsPasteboardTypeString || (nsPasteboardTypeString != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeString)):
			f |= platform.ClipboardText
		case nsPasteboardTypeHTML != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeHTML):
			f |= platform.ClipboardHTML
		case nsPasteboardTypeFileURL != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeFileURL):
			f |= platform.ClipboardFiles
		case nsPasteboardTypeURL != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeURL):
			f |= platform.ClipboardURLs
		case nsPasteboardTypePNG != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypePNG):
			hasPNG = true
		case nsPasteboardTypeTIFF != 0 && sendBool(typ, "isEqualToString:", nsPasteboardTypeTIFF):
			hasTIFF = true
		case isDarwinCustomType(name):
			f |= platform.ClipboardCustom
		}
	}
	// Finder accompanies copied files with a synthetic TIFF icon; explicit PNG
	// representations are still treated as image content.
	if hasPNG || (hasTIFF && f&platform.ClipboardFiles == 0) {
		f |= platform.ClipboardImage
	}
	return f
}

var darwinLegacyPasteboardTypes = map[string]struct{}{
	"NSStringPboardType":          {},
	"NSFilenamesPboardType":       {},
	"NSURLPboardType":             {},
	"NSHTMLPboardType":            {},
	"NSRTFPboardType":             {},
	"NSRTFDPboardType":            {},
	"NSTIFFPboardType":            {},
	"NSPICTPboardType":            {},
	"NSPDFPboardType":             {},
	"NSColorPboardType":           {},
	"NSFilesPromisePboardType":    {},
	"NSFontPboardType":            {},
	"NSRulerPboardType":           {},
	"NSVCardPboardType":           {},
	"NSInkTextPboardType":         {},
	"NSMultipleTextSelection":     {},
	"WebURLsWithTitlesPboardType": {},
}

func isDarwinCustomType(name string) bool {
	if name == "" {
		return false
	}
	lower := strings.ToLower(name)
	for _, prefix := range []string{"public.", "com.apple.", "dyn.", "org.nspasteboard."} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if _, legacy := darwinLegacyPasteboardTypes[name]; legacy {
		return false
	}
	return platform.ValidateCustomKey(name) == nil
}

// pasteboardImageType returns the image type to read from a pasteboard
// with the given types, PNG before TIFF. Finder accompanies copied files with
// a synthetic TIFF icon, which is ignored when NSURLPboardType file URLs exist.
func pasteboardImageType(types objc.ID) (typ objc.ID, mime string) {
	if hasPasteboardType(types, nsPasteboardTypePNG) {
		return nsPasteboardTypePNG, "image/png"
	}
	if !hasPasteboardType(types, nsPasteboardTypeFileURL) && hasPasteboardType(types, nsPasteboardTypeTIFF) {
		return nsPasteboardTypeTIFF, "image/tiff"
	}
	return 0, ""
}

// ReadClipboardData implements platform.Clipboard. Reading during the call
// keeps it part of the user's paste for the pasteboard privacy alert. An
// image this app promised is waited for (provideClipboardData).
func (a *app) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	assertMain("ReadClipboardData")
	var d platform.ClipboardData
	var err error
	a.readPasteboard(func() {
		d, err = readPasteboardDataWithOptions(a.pasteboard(), want, false)
	})
	if done != nil {
		a.Post(func() { done(d, err) })
	}
}

func readPasteboardData(pb objc.ID, want platform.ClipboardFormat) (platform.ClipboardData, error) {
	return readPasteboardDataWithOptions(pb, want, false)
}

func isDarwinClipboardDataEmpty(d platform.ClipboardData) bool {
	return !d.HasText &&
		d.Text == "" &&
		d.HTML == "" &&
		len(d.ImageBytes) == 0 &&
		len(d.Files) == 0 &&
		len(d.URLs) == 0 &&
		len(d.Custom) == 0
}

func readPasteboardDataWithOptions(pb objc.ID, want platform.ClipboardFormat, allowPartial bool) (platform.ClipboardData, error) {
	var d platform.ClipboardData
	if pb == 0 {
		return d, nil
	}
	var firstErr error
	recordErr := func(err error) bool {
		if err == nil {
			return false
		}
		if firstErr == nil {
			firstErr = err
		}
		return !allowPartial
	}

	types := send(pb, "types")
	if want&platform.ClipboardText != 0 && hasPasteboardType(types, nsPasteboardTypeString) {
		if data := send(pb, "dataForType:", nsPasteboardTypeString); data != 0 {
			b, err := goBytesLimited(data, platform.MaxDataPackageBytes)
			if err != nil {
				if recordErr(err) {
					return d, err
				}
			} else {
				d.Text = string(b)
				d.HasText = true
			}
		} else if str := send(pb, "stringForType:", nsPasteboardTypeString); str != 0 {
			s, err := goStringLimited(str, platform.MaxDataPackageBytes)
			if err != nil {
				if recordErr(err) {
					return d, err
				}
			} else {
				d.Text = s
				d.HasText = true
			}
		}
	}
	if want&platform.ClipboardHTML != 0 && hasPasteboardType(types, nsPasteboardTypeHTML) {
		data := send(pb, "dataForType:", nsPasteboardTypeHTML)
		if data != 0 {
			b, err := goBytesLimited(data, platform.MaxClipboardHTMLBytes)
			if err != nil {
				if recordErr(err) {
					return d, err
				}
			} else if html, err := platform.DecodeClipboardHTMLBytes(b); err != nil {
				if recordErr(err) {
					return d, err
				}
			} else {
				d.HTML = html
			}
		} else if str := send(pb, "stringForType:", nsPasteboardTypeHTML); str != 0 {
			s, err := goStringLimited(str, platform.MaxDataPackageBytes)
			if err != nil {
				if recordErr(err) {
					return d, err
				}
			} else {
				d.HTML = s
			}
		}
	}
	wantFiles := want&platform.ClipboardFiles != 0 && hasPasteboardType(types, nsPasteboardTypeFileURL)
	wantURLs := want&platform.ClipboardURLs != 0 && hasPasteboardType(types, nsPasteboardTypeURL)
	if wantFiles || wantURLs {
		files, urls, err := readPasteboardURLs(pb, types, wantFiles, wantURLs)
		if err != nil {
			if recordErr(err) {
				return d, err
			}
		} else {
			d.Files = files
			d.URLs = urls
		}
	}
	if want&platform.ClipboardCustom != 0 {
		totalCustom := 0
		for _, typ := range nsArrayObjects(types) {
			name := goString(typ)
			if !isDarwinCustomType(name) {
				continue
			}
			if len(d.Custom) >= platform.MaxCustomFormatsPerPackage {
				if recordErr(platform.ErrDataTooLarge) {
					return d, platform.ErrDataTooLarge
				}
				break
			}
			data := send(pb, "dataForType:", typ)
			if data == 0 {
				continue
			}
			remaining := platform.MaxDataPackageBytes - totalCustom
			b, err := goBytesLimited(data, remaining)
			if err != nil {
				if recordErr(err) {
					return d, err
				}
				continue
			}
			if len(b) == 0 {
				continue
			}
			totalCustom += len(b)
			if d.Custom == nil {
				d.Custom = make(map[string][]byte)
			}
			d.Custom[name] = b
		}
	}
	if want&platform.ClipboardImage != 0 {
		if typ, mime := pasteboardImageType(types); typ != 0 {
			if data := send(pb, "dataForType:", typ); data != 0 {
				b, err := goBytesLimited(data, platform.MaxClipboardImageBytes)
				if err != nil {
					if recordErr(err) {
						return d, err
					}
				} else if len(b) > 0 {
					d.ImageBytes, d.ImageType = b, mime
				}
			}
		}
	}
	if allowPartial && isDarwinClipboardDataEmpty(d) && firstErr != nil {
		return d, firstErr
	}
	return d, nil
}

func readPasteboardURLs(pb, types objc.ID, wantFiles, wantURLs bool) (files, urls []string, err error) {
	urlCls := objc.ID(class("NSURL"))
	if pb == 0 || urlCls == 0 {
		return nil, nil, nil
	}
	classes := send(class("NSArray"), "arrayWithObject:", urlCls)
	arr := send(pb, "readObjectsForClasses:options:", classes, objc.ID(0))
	var totalFiles, totalURLs int
	for _, u := range nsArrayObjects(arr) {
		if u == 0 {
			continue
		}
		if sendBool(u, "isFileURL") {
			if !wantFiles {
				continue
			}
			if fp := send(u, "filePathURL"); fp != 0 {
				u = fp
			}
			p, perr := goStringLimited(send(u, "path"), platform.MaxDataPackageBytes-totalFiles)
			if perr != nil {
				return nil, nil, perr
			}
			if p != "" {
				totalFiles += len(p)
				files = append(files, p)
			}
			continue
		}
		if !wantURLs {
			continue
		}
		abs, uerr := goStringLimited(send(u, "absoluteString"), platform.MaxDataPackageBytes-totalURLs)
		if uerr != nil {
			return nil, nil, uerr
		}
		if s := sanitizeDarwinURL(abs); s != "" {
			totalURLs += len(s)
			urls = append(urls, s)
		}
	}
	if len(files) == 0 && wantFiles && hasPasteboardType(types, nsPasteboardTypeFileURL) {
		if data := send(pb, "dataForType:", nsPasteboardTypeFileURL); data != 0 {
			b, err := goBytesLimited(data, platform.MaxDataPackageBytes)
			if err != nil {
				return nil, nil, err
			}
			if p, ok := platform.DecodeFileURI(strings.TrimSpace(string(b))); ok {
				files = []string{p}
			}
		}
	}
	if len(urls) == 0 && wantURLs && hasPasteboardType(types, nsPasteboardTypeURL) {
		if data := send(pb, "dataForType:", nsPasteboardTypeURL); data != 0 {
			b, err := goBytesLimited(data, platform.MaxDataPackageBytes)
			if err != nil {
				return nil, nil, err
			}
			if !bytes.HasPrefix(b, []byte("bplist00")) && !hasDarwinControlBytes(b) {
				if s := sanitizeDarwinURL(strings.ReplaceAll(string(b), "\x00", "")); s != "" {
					urls = []string{s}
				}
			}
		}
	}
	return files, urls, nil
}

func sanitizeDarwinURL(raw string) string {
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ""))
	if s == "" || len(s) > platform.MaxDataPackageBytes || strings.HasPrefix(s, "bplist00") {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return ""
		}
	}
	parsed, err := url.Parse(s)
	if err != nil || parsed.Scheme == "" || strings.EqualFold(parsed.Scheme, "file") {
		return ""
	}
	return s
}

func hasDarwinControlBytes(b []byte) bool {
	for _, c := range b {
		if (c < 0x20 && c != 0) || c == 0x7f {
			return true
		}
	}
	return false
}

// ClearClipboard implements platform.Clipboard.
func (a *app) ClearClipboard() error {
	assertMain("ClearClipboard")
	withPool(func() { send(a.pasteboard(), "clearContents") })
	a.clip.drop()
	return nil
}

// OwnsClipboard implements platform.Clipboard by comparing changeCount,
// without reading the content.
func (a *app) OwnsClipboard() bool {
	assertMain("OwnsClipboard")
	var owns bool
	withPool(func() { owns = a.clip.current(a.pasteboard()) })
	return owns
}

// nsData returns an autoreleased NSData holding a copy of b.
func nsData(b []byte) objc.ID {
	if len(b) == 0 {
		return send(class("NSData"), "data")
	}
	data := send(class("NSData"), "dataWithBytes:length:", unsafe.Pointer(&b[0]), uint64(len(b)))
	runtime.KeepAlive(b)
	return data
}

// goBytes copies an NSData into Go (nil for nil or empty data).
func goBytes(data objc.ID) []byte {
	if data == 0 {
		return nil
	}
	n := uint64(send(data, "length"))
	if n == 0 {
		return nil
	}
	b := make([]byte, n)
	send(data, "getBytes:length:", unsafe.Pointer(&b[0]), n)
	runtime.KeepAlive(b)
	return b
}

// goBytesLimited copies NSData after checking [data length] against maxBytes
// before allocating (maxBytes < 0 allows unbounded reads).
func goBytesLimited(data objc.ID, maxBytes int) ([]byte, error) {
	if data == 0 {
		return nil, nil
	}
	n := uint64(send(data, "length"))
	if maxBytes >= 0 && n > uint64(maxBytes) {
		return nil, platform.ErrDataTooLarge
	}
	if n == 0 {
		return []byte{}, nil
	}
	b := make([]byte, n)
	send(data, "getBytes:length:", unsafe.Pointer(&b[0]), n)
	runtime.KeepAlive(b)
	return b, nil
}

// goStringLimited copies an NSString after checking its UTF-8 byte length
// against maxBytes before allocating Go memory (maxBytes < 0 allows unbounded reads).
func goStringLimited(str objc.ID, maxBytes int) (string, error) {
	if str == 0 {
		return "", nil
	}
	n := uint64(send(str, "lengthOfBytesUsingEncoding:", nsUTF8Encoding))
	if maxBytes >= 0 && n > uint64(maxBytes) {
		return "", platform.ErrDataTooLarge
	}
	if n == 0 {
		return "", nil
	}
	if n > maxStringLength {
		n = maxStringLength
	}
	p := msgPtr(str, sel("UTF8String"))
	if p == nil {
		return "", nil
	}
	return string(unsafe.Slice((*byte)(p), n)), nil
}
