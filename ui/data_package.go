package ui

import (
	"errors"
	"fmt"
	"image"
	"reflect"
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

// DataFormat is a bitmask identifying the formats present in a DataPackage or
// held on the clipboard. Every bit matches platform.ClipboardFormat.
type DataFormat uint16

const (
	DataFormatText   DataFormat = 1 << iota // plain UTF-8 text
	DataFormatImage                         // bitmap image
	DataFormatHTML                          // HTML markup fragment
	DataFormatURLs                          // list of URL strings
	DataFormatFiles                         // list of FileHandle entries
	DataFormatCustom                        // custom MIME or reverse-DNS payloads
)

// DataPackage is a multi-representation data payload exchanged through the
// clipboard, drag-and-drop, or share targets.
type DataPackage struct {
	Text      string
	HTML      string
	Image     image.Image
	URLs      []string
	Files     []FileHandle
	Custom    map[string][]byte
	Sensitive bool
}

// TextPackage constructs a DataPackage carrying plain text.
func TextPackage(s string) DataPackage { return DataPackage{Text: s} }

// HTMLPackage constructs a DataPackage carrying an HTML snippet and an optional
// plain-text fallback.
func HTMLPackage(html, plainFallback string) DataPackage {
	return DataPackage{Text: plainFallback, HTML: html}
}

// ImagePackage constructs a DataPackage carrying a bitmap image.
func ImagePackage(img image.Image) DataPackage { return DataPackage{Image: img} }

// FilesPackage constructs a DataPackage carrying one or more file handles.
func FilesPackage(files ...FileHandle) DataPackage {
	return DataPackage{Files: slices.Clone(files)}
}

// URLsPackage constructs a DataPackage carrying one or more URL strings.
func URLsPackage(urls ...string) DataPackage {
	return DataPackage{URLs: slices.Clone(urls)}
}

// Formats returns the set of standard DataFormat representations populated in p.
func (p DataPackage) Formats() DataFormat {
	var f DataFormat
	if p.Text != "" {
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
	if len(p.Files) > 0 {
		f |= DataFormatFiles
	}
	if len(p.Custom) > 0 {
		f |= DataFormatCustom
	}
	return f
}

// IsEmpty reports whether p carries no text, HTML, image, URLs, files, or custom payloads.
func (p DataPackage) IsEmpty() bool {
	return p.Formats() == 0 && len(p.Custom) == 0
}

// Close closes every FileHandle attached to p and joins any errors.
func (p DataPackage) Close() error {
	var errs []error
	for _, f := range p.Files {
		if f != nil {
			if err := f.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func cloneCustomMap(src map[string][]byte) map[string][]byte {
	return platform.CloneCustomMap(src)
}

// cloneNonEmptyCustomMap deep-clones src while dropping zero-length custom
// entries left by external processes. It returns nil when no entries remain.
func cloneNonEmptyCustomMap(src map[string][]byte) map[string][]byte {
	if len(src) == 0 {
		return nil
	}
	var dst map[string][]byte
	for k, v := range src {
		if len(v) == 0 {
			continue
		}
		if dst == nil {
			dst = make(map[string][]byte, len(src))
		}
		dst[k] = slices.Clone(v)
	}
	return dst
}

// Only Bounds is application code here. A typed nil may even have a
// working Bounds method, so reject it before calling into the image.
func validatePackageImage(img image.Image) (err error) {
	v := reflect.ValueOf(img)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		if v.IsNil() {
			return errEmptyClipboardImage
		}
	}
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("ui: image Bounds panic: %v", value)
		}
	}()
	if img.Bounds().Empty() {
		return errEmptyClipboardImage
	}
	return nil
}

func validatePackageWithMode(pkg DataPackage, writable bool) error {
	if pkg.Image != nil {
		if err := validatePackageImage(pkg.Image); err != nil {
			return err
		}
	}
	var filePaths []string
	if len(pkg.Files) > 0 {
		filePaths = make([]string, 0, len(pkg.Files))
		for _, f := range pkg.Files {
			if f == nil {
				continue
			}
			if p := f.Path(); p != "" {
				filePaths = append(filePaths, p)
			}
		}
	}
	pd := platform.ClipboardData{
		Text:   pkg.Text,
		HTML:   pkg.HTML,
		URLs:   pkg.URLs,
		Files:  filePaths,
		Custom: pkg.Custom,
	}
	var err error
	if writable {
		err = platform.ValidateClipboardData(pd)
	} else {
		err = platform.ValidateReadableClipboardData(pd)
	}
	if err != nil {
		return fmt.Errorf("ui: %w", err)
	}
	return nil
}

func validateDataPackage(pkg DataPackage) error {
	return validatePackageWithMode(pkg, true)
}

func validateReadableDataPackage(pkg DataPackage) error {
	return validatePackageWithMode(pkg, false)
}

func (p DataPackage) only(want DataFormat) DataPackage {
	var out DataPackage
	if want&DataFormatText != 0 {
		out.Text = p.Text
	}
	if want&DataFormatImage != 0 {
		out.Image = p.Image
	}
	if want&DataFormatHTML != 0 {
		out.HTML = p.HTML
	}
	if want&DataFormatURLs != 0 && len(p.URLs) > 0 {
		out.URLs = slices.Clone(p.URLs)
	}
	if want&DataFormatFiles != 0 && len(p.Files) > 0 {
		out.Files = slices.Clone(p.Files)
	}
	if want&DataFormatCustom != 0 && len(p.Custom) > 0 {
		out.Custom = cloneCustomMap(p.Custom)
	}
	return out
}

func dataPackageFromClipboard(d platform.ClipboardData, want DataFormat) DataPackage {
	var pkg DataPackage
	if want&DataFormatText != 0 {
		pkg.Text = d.Text
	}
	if want&DataFormatHTML != 0 {
		pkg.HTML = d.HTML
	}
	if want&DataFormatURLs != 0 && len(d.URLs) > 0 {
		pkg.URLs = slices.Clone(d.URLs)
	}
	if want&DataFormatFiles != 0 && len(d.Files) > 0 {
		pkg.Files = make([]FileHandle, 0, len(d.Files))
		for _, path := range d.Files {
			if path != "" {
				pkg.Files = append(pkg.Files, LocalFile(path))
			}
		}
	}
	if want&DataFormatCustom != 0 && len(d.Custom) > 0 {
		pkg.Custom = cloneNonEmptyCustomMap(d.Custom)
	}
	return pkg
}
