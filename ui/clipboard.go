package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"slices"
	"sync/atomic"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	errEmptyClipboardImage = errors.New("ui: clipboard image has no pixels")
	errClipboardImageSize  = fmt.Errorf("ui: clipboard image too large: %w", platform.ErrDataTooLarge)
	errClipboardCanceled   = errors.New("ui: clipboard image replaced")
	errClipboardFilePath   = errors.New("ui: clipboard files require local paths")
)

func (a *App) writeClipboardText(s string) error {
	if cb := a.clipboard(); cb != nil {
		if err := cb.WriteClipboardText(s); err != nil {
			return err
		}
		a.clipLast = TextPackage(s)
		return nil
	}
	a.textClipboard().WriteClipboard(s)
	return nil
}

func (a *App) readClipboard() (string, bool) {
	text, ok := a.textClipboard().ReadClipboard()
	if len(text) > platform.MaxDataPackageBytes {
		return "", false
	}
	return text, ok
}

// WriteClipboard replaces the system clipboard with pkg before returning: from
// then on every paste in this app or another observes pkg. Empty DataPackage
// values clear the clipboard like ClearClipboard.
//
// When pkg.Image is non-nil, its PNG representation is encoded off the UI
// thread; callers must leave pkg.Image pixels unchanged after WriteClipboard.
// Platforms that support only plain text return ErrUnsupported when non-text
// payloads are supplied and ignore Sensitive.
func (a *App) WriteClipboard(pkg DataPackage) error {
	if pkg.IsEmpty() {
		return a.ClearClipboard()
	}
	if err := validateDataPackage(pkg); err != nil {
		return err
	}
	mem := a.memClipboardIfHeadless()
	cb := a.clipboard()
	if mem == nil && cb == nil {
		hasNonText := pkg.Image != nil || pkg.HTML != "" || len(pkg.URLs) > 0 || len(pkg.Files) > 0 || len(pkg.Custom) > 0
		if hasNonText {
			return ErrUnsupported
		}
		return a.writeClipboardText(pkg.Text)
	}
	var filePaths []string
	var keptFiles, keptLocalFiles []FileHandle
	for _, f := range pkg.Files {
		if f == nil {
			continue
		}
		keptFiles = append(keptFiles, f)
		if p := f.Path(); p != "" {
			filePaths = append(filePaths, p)
			keptLocalFiles = append(keptLocalFiles, f)
		}
	}
	if mem == nil && len(pkg.Files) > 0 && len(filePaths) == 0 {
		return errClipboardFilePath
	}
	d := platform.ClipboardData{
		Text:      pkg.Text,
		HTML:      pkg.HTML,
		URLs:      slices.Clone(pkg.URLs),
		Files:     filePaths,
		Custom:    cloneCustomMap(pkg.Custom),
		Sensitive: pkg.Sensitive,
	}
	var img *clipboardImage
	if pkg.Image != nil {
		img = a.encodeClipboardImage(pkg.Image)
		d.Image = img
	}
	if err := cb.WriteClipboardData(d); err != nil {
		if img != nil {
			img.Cancel()
		}
		return err
	}
	lastFiles := keptLocalFiles
	if mem != nil {
		mem.html = pkg.HTML
		mem.urls = slices.Clone(pkg.URLs)
		mem.files = keptFiles
		mem.custom = cloneCustomMap(pkg.Custom)
		lastFiles = keptFiles
	}
	a.clipLast = DataPackage{
		Text:      pkg.Text,
		HTML:      pkg.HTML,
		Image:     pkg.Image,
		URLs:      slices.Clone(pkg.URLs),
		Files:     lastFiles,
		Custom:    cloneCustomMap(pkg.Custom),
		Sensitive: pkg.Sensitive,
	}
	return nil
}

// ClipboardFormats reports which formats the clipboard holds without reading
// content when the platform provides type metadata (macOS, Windows, X11).
func (a *App) ClipboardFormats() DataFormat {
	if mem := a.memClipboardIfHeadless(); mem != nil {
		return mem.dataFormats()
	}
	if cb := a.clipboard(); cb != nil {
		return DataFormat(cb.ClipboardFormats())
	}
	if _, ok := a.readClipboard(); ok {
		return DataFormatText
	}
	return 0
}

// ReadClipboard reads the formats in want that the clipboard currently holds
// and delivers the result asynchronously on the UI thread via done (never
// re-entrant). Canceling ctx before completion reports ErrCanceled.
func (a *App) ReadClipboard(ctx context.Context, want DataFormat, done func(DataPackage, error)) {
	if done == nil {
		return
	}
	a.clipWork.Add(1)
	var delivered atomic.Bool
	var stopWatch func() bool
	finish := func(pkg DataPackage, err error) {
		if !delivered.CompareAndSwap(false, true) {
			return
		}
		// A queued read may run before the cancellation watcher.
		if ctx != nil && ctx.Err() != nil {
			pkg, err = DataPackage{}, ErrCanceled
		}
		if stopWatch != nil {
			stopWatch()
		}
		done(pkg, err)
		// Updates done posts run before busy work settles.
		a.post(func() {
			a.clipWork.Add(-1)
			a.clipboardWorkDone()
		})
	}
	if ctx != nil && ctx.Done() != nil {
		cancel := func() { a.post(func() { finish(DataPackage{}, ErrCanceled) }) }
		if ctx.Err() != nil {
			cancel()
			return
		}
		stopWatch = context.AfterFunc(ctx, cancel)
	}
	mem := a.memClipboardIfHeadless()
	platformWant := platform.ClipboardFormat(want)
	if a.OwnsClipboard() {
		pkg := a.clipLast.only(want)
		a.post(func() { finish(pkg, nil) })
		return
	}
	if mem != nil {
		mem.readDataPackage(want, finish)
		return
	}
	cb := a.clipboard()
	if cb == nil {
		var pkg DataPackage
		var err error
		if want&DataFormatText != 0 {
			pkg.Text, _ = a.textClipboard().ReadClipboard()
		}
		if err = validateReadableDataPackage(pkg); err != nil {
			pkg = DataPackage{}
		} else if want&^DataFormatText != 0 {
			err = ErrUnsupported
		}
		a.post(func() { finish(pkg, err) })
		return
	}
	if want == 0 {
		a.post(func() { finish(DataPackage{}, nil) })
		return
	}
	cb.ReadClipboardData(platformWant, func(d platform.ClipboardData, err error) {
		if validationErr := platform.ValidateReadableClipboardData(d); validationErr != nil {
			finish(DataPackage{}, fmt.Errorf("ui: %w", validationErr))
			return
		}
		pkg := dataPackageFromClipboard(d, want)
		if err != nil || want&DataFormatImage == 0 || len(d.ImageBytes) == 0 {
			finish(pkg, err)
			return
		}
		go func() {
			pkg.Image, err = decodeClipboardImage(d.ImageBytes, d.ImageType)
			a.post(func() { finish(pkg, err) })
		}()
	})
}

// ClearClipboard clears the clipboard contents.
func (a *App) ClearClipboard() error {
	if cb := a.clipboard(); cb != nil {
		if err := cb.ClearClipboard(); err != nil {
			return err
		}
		a.clipLast = DataPackage{}
		return nil
	}
	a.textClipboard().WriteClipboard("")
	a.clipLast = DataPackage{}
	return nil
}

// OwnsClipboard reports whether the clipboard still holds what this app last wrote.
func (a *App) OwnsClipboard() bool {
	if cb := a.clipboard(); cb != nil {
		return cb.OwnsClipboard()
	}
	return false
}

// Cx forwarding helpers for clipboard access.
func (cx *Cx) WriteClipboard(pkg DataPackage) error { return cx.App().WriteClipboard(pkg) }
func (cx *Cx) ReadClipboard(ctx context.Context, want DataFormat, done func(DataPackage, error)) {
	cx.App().ReadClipboard(ctx, want, done)
}
func (cx *Cx) ClipboardFormats() DataFormat { return cx.App().ClipboardFormats() }
func (cx *Cx) ClearClipboard() error        { return cx.App().ClearClipboard() }
func (cx *Cx) OwnsClipboard() bool          { return cx.App().OwnsClipboard() }

func (a *App) textClipboard() interface {
	ReadClipboard() (string, bool)
	WriteClipboard(string)
} {
	if a.plat != nil {
		return a.plat
	}
	return a.memClipboard()
}

func (a *App) clipboard() platform.Clipboard {
	if a.plat == nil {
		return a.memClipboard()
	}
	cb, _ := a.plat.(platform.Clipboard)
	return cb
}

func (a *App) memClipboardIfHeadless() *memClipboard {
	if a.plat != nil {
		return nil
	}
	return a.memClipboard()
}

func (a *App) memClipboard() *memClipboard {
	if a.clipMem == nil {
		a.clipMem = &memClipboard{post: a.post}
	}
	return a.clipMem
}

func (a *App) clipboardWorkDone() {
	a.eachRuntime(func(w *windowRuntime) {
		w.resolveWaiters()
	})
}

type clipboardImage struct {
	img      image.Image
	done     chan struct{}
	canceled atomic.Bool
	png      []byte
}

func (c *clipboardImage) Done() <-chan struct{} { return c.done }
func (c *clipboardImage) PNG() []byte           { <-c.done; return c.png }
func (c *clipboardImage) Image() image.Image    { return c.img }
func (c *clipboardImage) Cancel()               { c.canceled.Store(true) }

// encodeClipboardImage starts encoding img. Until it ends the windows
// count as busy.
func (a *App) encodeClipboardImage(img image.Image) *clipboardImage {
	return a.encodePackageImage(img, func(err error) {
		a.post(func() { a.reportError(err) })
	})
}

// onError runs on the worker before Done closes so a share can cancel
// its platform request before a partial payload is presented.
func (a *App) encodePackageImage(img image.Image, onError func(error)) *clipboardImage {
	c := &clipboardImage{img: img, done: make(chan struct{})}
	a.clipWork.Add(1)
	go func() {
		defer func() {
			// Even a shutting-down pump may drop the final wakeup.
			a.clipWork.Add(-1)
			close(c.done)
			a.post(a.clipboardWorkDone)
		}()
		var buf bytes.Buffer
		// The writer fails once canceled, which makes the encoder return
		// within one compressed block.
		err := encodePackagePNG(cancelWriter{&buf, &c.canceled}, img)
		if c.canceled.Load() {
			return
		}
		if err != nil {
			onError(err)
			return
		}
		c.png = buf.Bytes()
	}()
	return c
}

// png.Encode calls application-supplied methods including Bounds and At.
func encodePackagePNG(w io.Writer, img image.Image) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("ui: image encoder panic: %v", value)
		}
	}()
	return png.Encode(w, img)
}

type cancelWriter struct {
	w        io.Writer
	canceled *atomic.Bool
}

func (w cancelWriter) Write(p []byte) (int, error) {
	if w.canceled.Load() {
		return 0, errClipboardCanceled
	}
	return w.w.Write(p)
}

// clipboardPNGDecode can be replaced by tests of the clipboard decode paths.
var clipboardPNGDecode = png.Decode

// decodeClipboardImage decodes clipboard image data of the given MIME type.
func decodeClipboardImage(data []byte, typ string) (img image.Image, err error) {
	if len(data) > platform.MaxClipboardImageBytes {
		return nil, errClipboardImageSize
	}
	defer func() {
		if value := recover(); value != nil {
			img = nil
			err = fmt.Errorf("ui: clipboard image: decoder panic: %v", value)
		}
	}()

	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	switch typ {
	case "image/png":
		config, decode = png.DecodeConfig, clipboardPNGDecode
	case "image/tiff":
		config, decode = tiff.DecodeConfig, tiff.Decode
	case "image/bmp":
		config, decode = bmp.DecodeConfig, bmp.Decode
	case "image/jpeg":
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	default:
		return nil, fmt.Errorf("ui: clipboard image type %q not supported", typ)
	}
	cfg, err := config(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("ui: clipboard image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errEmptyClipboardImage
	}
	if err := checkSourceImageSize(cfg.Width, cfg.Height); err != nil {
		return nil, errClipboardImageSize
	}
	img, err = decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("ui: clipboard image: %w", err)
	}
	if b := img.Bounds(); b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return nil, fmt.Errorf("ui: clipboard image dimensions disagree with header")
	}
	return img, nil
}

// memClipboard is the headless clipboard standing in for the OS clipboard.
type memClipboard struct {
	post      func(func())
	text      string
	hasText   bool
	html      string
	image     platform.PendingImage
	png       []byte
	urls      []string
	files     []FileHandle
	custom    map[string][]byte
	sensitive bool
	owned     bool
}

func (m *memClipboard) replace() {
	if m.image != nil {
		m.image.Cancel()
	}
	*m = memClipboard{post: m.post}
}

func (m *memClipboard) WriteClipboard(s string) { _ = m.WriteClipboardText(s) }

func (m *memClipboard) WriteClipboardText(s string) error {
	m.replace()
	m.text, m.hasText, m.owned = s, true, true
	return nil
}

func (m *memClipboard) ReadClipboard() (string, bool) { return m.text, m.hasText }

func (m *memClipboard) dataFormats() DataFormat {
	var f DataFormat
	if m.hasText {
		f |= DataFormatText
	}
	if m.image != nil || m.png != nil {
		f |= DataFormatImage
	}
	if m.html != "" {
		f |= DataFormatHTML
	}
	if len(m.urls) > 0 {
		f |= DataFormatURLs
	}
	if len(m.files) > 0 {
		f |= DataFormatFiles
	}
	if len(m.custom) > 0 {
		f |= DataFormatCustom
	}
	return f
}

func (m *memClipboard) ClipboardFormats() platform.ClipboardFormat {
	return platform.ClipboardFormat(m.dataFormats())
}

func (m *memClipboard) WriteClipboardData(d platform.ClipboardData) error {
	if err := platform.ValidateClipboardData(d); err != nil {
		return err
	}
	m.replace()
	m.text, m.hasText = d.Text, d.Text != ""
	m.html = d.HTML
	m.image = d.Image
	m.urls = slices.Clone(d.URLs)
	if len(d.Files) > 0 {
		m.files = make([]FileHandle, 0, len(d.Files))
		for _, path := range d.Files {
			if path != "" {
				m.files = append(m.files, LocalFile(path))
			}
		}
	}
	m.custom = cloneCustomMap(d.Custom)
	m.sensitive, m.owned = d.Sensitive, true
	return nil
}

func (m *memClipboard) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	var d platform.ClipboardData
	if want&platform.ClipboardText != 0 {
		d.Text = m.text
	}
	if want&platform.ClipboardHTML != 0 {
		d.HTML = m.html
	}
	if want&platform.ClipboardURLs != 0 && len(m.urls) > 0 {
		d.URLs = slices.Clone(m.urls)
	}
	if want&platform.ClipboardFiles != 0 && len(m.files) > 0 {
		d.Files = make([]string, 0, len(m.files))
		for _, f := range m.files {
			if f != nil && f.Path() != "" {
				d.Files = append(d.Files, f.Path())
			}
		}
	}
	if want&platform.ClipboardCustom != 0 && len(m.custom) > 0 {
		d.Custom = cloneNonEmptyCustomMap(m.custom)
	}
	if want&platform.ClipboardImage != 0 {
		if d.ImageBytes = m.png; m.image != nil {
			d.ImageBytes = m.image.PNG()
		}
		if d.ImageBytes != nil {
			d.ImageType = "image/png"
		}
	}
	m.post(func() { done(d, nil) })
}

func (m *memClipboard) readDataPackage(want DataFormat, finish func(DataPackage, error)) {
	pkg := DataPackage{}
	if want&DataFormatText != 0 {
		pkg.Text = m.text
	}
	if want&DataFormatHTML != 0 {
		pkg.HTML = m.html
	}
	if want&DataFormatURLs != 0 && len(m.urls) > 0 {
		pkg.URLs = slices.Clone(m.urls)
	}
	if want&DataFormatFiles != 0 && len(m.files) > 0 {
		pkg.Files = slices.Clone(m.files)
	}
	if want&DataFormatCustom != 0 && len(m.custom) > 0 {
		pkg.Custom = m.custom
	}
	if err := validateReadableDataPackage(pkg); err != nil {
		m.post(func() { finish(DataPackage{}, err) })
		return
	}
	pkg.Custom = cloneNonEmptyCustomMap(pkg.Custom)
	if want&DataFormatImage != 0 {
		pngBytes := m.png
		if m.image != nil {
			pngBytes = m.image.PNG()
		}
		if len(pngBytes) > 0 {
			var err error
			pkg.Image, err = decodeClipboardImage(pngBytes, "image/png")
			m.post(func() { finish(pkg, err) })
			return
		}
	}
	m.post(func() { finish(pkg, nil) })
}

func (m *memClipboard) ClearClipboard() error {
	m.replace()
	return nil
}

func (m *memClipboard) OwnsClipboard() bool { return m.owned }
