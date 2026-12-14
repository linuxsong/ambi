package x11

import (
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

var x11StandardTargetNames = map[string]struct{}{
	"targets":                             {},
	"timestamp":                           {},
	"multiple":                            {},
	"save_targets":                        {},
	"delete":                              {},
	"insert_selection":                    {},
	"insert_property":                     {},
	"incr":                                {},
	"utf8_string":                         {},
	"text":                                {},
	"string":                              {},
	"compound_text":                       {},
	"atom":                                {},
	"atom_pair":                           {},
	"pixmap":                              {},
	"bitmap":                              {},
	"drawable":                            {},
	"colormap":                            {},
	"span":                                {},
	"integer":                             {},
	"text/plain":                          {},
	"text/plain;charset=utf-8":            {},
	"text/plain;charset=us-ascii":         {},
	"text/html":                           {},
	"text/html;charset=utf-8":             {},
	"text/uri-list":                       {},
	"text/x-moz-url":                      {},
	"x-special/gnome-copied-files":        {},
	"application/vnd.portal.filetransfer": {},
	"x-kde-passwordmanagerhint":           {},
	"image/png":                           {},
	"image/bmp":                           {},
	"image/jpeg":                          {},
	"image/tiff":                          {},
	"image/webp":                          {},
	"image/gif":                           {},
	"image/svg+xml":                       {},
	"clipboard":                           {},
	"clipboard_manager":                   {},
	"primary":                             {},
	"secondary":                           {},
}

// isX11CustomTargetName reports whether atom name represents an application-defined
// custom MIME/UTI format rather than an ICCCM meta-atom or built-in standard type.
func isX11CustomTargetName(name string) bool {
	if name == "" {
		return false
	}
	lower := strings.ToLower(name)
	if _, builtin := x11StandardTargetNames[lower]; builtin {
		return false
	}
	if strings.HasPrefix(lower, "xdnd") || strings.HasPrefix(lower, "_net_") ||
		strings.HasPrefix(lower, "_ambi_") || strings.HasPrefix(lower, "wm_") {
		return false
	}
	return platform.ValidateCustomKey(name) == nil
}

// incrAccumulator bounds incoming X11 INCR selection chunks before copying or
// appending so oversized streams abort immediately at maxBytes (maxBytes < 0 allows unbounded).
type incrAccumulator struct {
	maxBytes int
	total    int
	buf      []byte
}

func (a *incrAccumulator) push(chunk []byte) error {
	if len(chunk) == 0 {
		return nil
	}
	if a.maxBytes >= 0 && len(chunk) > a.maxBytes-a.total {
		a.buf = nil
		return platform.ErrDataTooLarge
	}
	a.total += len(chunk)
	a.buf = append(a.buf, chunk...)
	return nil
}
