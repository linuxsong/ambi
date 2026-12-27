package core

import (
	"errors"
	"fmt"
	"image"
	"image/draw"
	"reflect"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

// DataFormat is a bitmask of payload representations exchanged through
// clipboard, drag-and-drop, and sharing APIs.
type DataFormat uint16

const (
	DataFormatText   DataFormat = 1 << iota // plain UTF-8 text
	DataFormatImage                         // bitmap image
	DataFormatHTML                          // HTML markup fragment
	DataFormatURLs                          // list of URL strings
	DataFormatFiles                         // list of FileHandle entries
	DataFormatCustom                        // custom MIME or reverse-DNS payloads
)

// Compile-time lockstep guarantee between core.DataFormat and platform.ClipboardFormat.
var (
	_ [DataFormatText ^ DataFormat(platform.ClipboardText)]struct{}
	_ [DataFormatImage ^ DataFormat(platform.ClipboardImage)]struct{}
	_ [DataFormatHTML ^ DataFormat(platform.ClipboardHTML)]struct{}
	_ [DataFormatURLs ^ DataFormat(platform.ClipboardURLs)]struct{}
	_ [DataFormatFiles ^ DataFormat(platform.ClipboardFiles)]struct{}
	_ [DataFormatCustom ^ DataFormat(platform.ClipboardCustom)]struct{}
)

const (
	maxPackageImageDim    = 8192
	maxPackageImagePixels = 32_000_000
)

// DataPackage carries multi-format data exchanged across clipboard,
// drag-and-drop, and sharing boundaries (ADR-083, D4470).
type DataPackage struct {
	Text      string
	HTML      string
	Image     image.Image
	URLs      []string
	Files     []FileHandle
	Custom    map[string][]byte
	Sensitive bool

	// hasText records explicit empty text presence (e.g. TextPackage("")).
	hasText bool
}

// TextPackage constructs a DataPackage carrying plain text, including empty
// text (IsEmpty() == false, Formats() == DataFormatText).
func TextPackage(s string) DataPackage {
	return DataPackage{Text: s, hasText: true}
}

// HTMLPackage constructs a DataPackage carrying an HTML fragment and an
// optional plain-text fallback.
func HTMLPackage(html, plainFallback string) DataPackage {
	return DataPackage{
		Text:    plainFallback,
		HTML:    html,
		hasText: plainFallback != "",
	}
}

// ImagePackage constructs a DataPackage carrying a bitmap image.
func ImagePackage(img image.Image) DataPackage {
	return DataPackage{Image: img}
}

// FilesPackage constructs a DataPackage carrying a cloned slice of file handles.
func FilesPackage(files ...FileHandle) DataPackage {
	return DataPackage{Files: slices.Clone(files)}
}

// URLsPackage constructs a DataPackage carrying a cloned slice of URL strings.
func URLsPackage(urls ...string) DataPackage {
	return DataPackage{URLs: slices.Clone(urls)}
}

func hasNonNilFile(files []FileHandle) bool {
	for _, h := range files {
		if !isNilFileHandle(h) {
			return true
		}
	}
	return false
}

// Formats returns the DataFormat bitmask populated in p.
func (p DataPackage) Formats() DataFormat {
	var f DataFormat
	if p.hasText || p.Text != "" {
		f |= DataFormatText
	}
	if p.Image != nil {
		f |= DataFormatImage
	}
	if p.HTML != "" {
		f |= DataFormatHTML
	}
	if len(p.URLs) > 0 {
		f |= DataFormatURLs
	}
	if hasNonNilFile(p.Files) {
		f |= DataFormatFiles
	}
	if len(p.Custom) > 0 {
		f |= DataFormatCustom
	}
	return f
}

// IsEmpty reports whether p carries no populated format.
func (p DataPackage) IsEmpty() bool {
	return p.Formats() == 0
}

// Close closes every non-nil FileHandle in p.Files with panic isolation,
// joining all non-panic close errors. If any Close panics, all remaining
// handles are still closed before the first panic is re-thrown.
func (p DataPackage) Close() error {
	return closeDataPackageWithPanicIsolation(p)
}

func isTypedNilImage(img image.Image) bool {
	if img == nil {
		return true
	}
	rv := reflect.ValueOf(img)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func validateAndClonePackageImage(img image.Image) (dst image.Image, err error) {
	if isTypedNilImage(img) {
		return nil, fmt.Errorf("%w: nil image", ErrInvalidInput)
	}
	defer func() {
		if r := recover(); r != nil {
			dst = nil
			err = fmt.Errorf("%w: clipboard image read panicked: %v", ErrInvalidInput, r)
		}
	}()
	b := img.Bounds()
	dx, dy := b.Dx(), b.Dy()
	if dx <= 0 || dy <= 0 {
		return nil, fmt.Errorf("%w: empty image dimensions %dx%d", ErrInvalidInput, dx, dy)
	}
	if dx > maxPackageImageDim || dy > maxPackageImageDim || dx > maxPackageImagePixels/dy {
		return nil, fmt.Errorf("%w: image dimensions %dx%d exceed limit", ErrDataTooLarge, dx, dy)
	}
	rgba := image.NewRGBA(b)
	draw.Draw(rgba, b, img, b.Min, draw.Src)
	return rgba, nil
}

func validateAndCloneDataPackage(pkg DataPackage) (image.Image, error) {
	if pkg.IsEmpty() {
		return nil, fmt.Errorf("%w: empty DataPackage", ErrInvalidInput)
	}
	totalPathBytes := 0
	for _, h := range pkg.Files {
		if isNilFileHandle(h) {
			continue
		}
		n := len(h.Path())
		if n > platform.MaxDataPackageBytes || totalPathBytes > platform.MaxDataPackageBytes-n {
			return nil, fmt.Errorf("%w: file path list exceeds %d bytes", ErrDataTooLarge, platform.MaxDataPackageBytes)
		}
		totalPathBytes += n
	}
	cd := platform.ClipboardData{
		Text:      pkg.Text,
		HasText:   pkg.hasText,
		HTML:      pkg.HTML,
		URLs:      pkg.URLs,
		Custom:    pkg.Custom,
		Sensitive: pkg.Sensitive,
	}
	if err := platform.ValidateClipboardData(cd); err != nil {
		if errors.Is(err, ErrDataTooLarge) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	if pkg.Image == nil {
		return nil, nil
	}
	return validateAndClonePackageImage(pkg.Image)
}

func validateReadableDataPackage(d platform.ClipboardData) error {
	return platform.ValidateReadableClipboardData(d)
}

func cloneNonEmptyCustomMap(src map[string][]byte) map[string][]byte {
	if len(src) == 0 {
		return nil
	}
	var out map[string][]byte
	for k, v := range src {
		if len(v) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string][]byte, len(src))
		}
		out[k] = slices.Clone(v)
	}
	return out
}
