package wayland

import (
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	clipboardTextUTF8     = "text/plain;charset=utf-8"
	clipboardTextPlain    = "text/plain"
	clipboardHTML         = "text/html"
	clipboardHTMLUTF8     = "text/html;charset=utf-8"
	clipboardPNG          = "image/png"
	clipboardSensitive    = "x-kde-passwordManagerHint"
	clipboardURIList      = "text/uri-list"
	clipboardGnomeFiles   = "x-special/gnome-copied-files"
	clipboardFileTransfer = "application/vnd.portal.filetransfer"
)

var (
	clipboardTextTypes  = [...]string{clipboardTextUTF8, "UTF8_STRING", clipboardTextPlain, "TEXT", "STRING"}
	clipboardHTMLTypes  = [...]string{clipboardHTML, clipboardHTMLUTF8}
	clipboardImageTypes = [...]string{clipboardPNG, "image/bmp", "image/jpeg"}
)

var waylandBuiltinMIMEs = map[string]struct{}{
	"text/plain":                          {},
	"text/plain;charset=utf-8":            {},
	"text/plain;charset=us-ascii":         {},
	"utf8_string":                         {},
	"text":                                {},
	"string":                              {},
	"compound_text":                       {},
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
	"targets":                             {},
	"timestamp":                           {},
	"multiple":                            {},
	"save_targets":                        {},
	"delete":                              {},
}

func isWaylandCustomMIME(wireName string) bool {
	if wireName == "" {
		return false
	}
	lower := strings.ToLower(wireName)
	if _, skip := waylandBuiltinMIMEs[lower]; skip {
		return false
	}
	for _, prefix := range []string{"_net_", "_ambi_", "wm_", "xdnd"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return platform.ValidateCustomKey(wireName) == nil
}

type waylandOfferInfo struct {
	formats     platform.ClipboardFormat
	textMIME    string
	htmlMIME    string
	imageMIME   string
	portalMIME  string
	uriListMIME string
	gnomeMIME   string
	customMIMEs []string
}

func preferredFromTypes(types map[string]string, candidates []string) string {
	for _, typ := range candidates {
		if name := types[strings.ToLower(typ)]; name != "" {
			return name
		}
	}
	return ""
}

func classifyWaylandOffer(types map[string]string) waylandOfferInfo {
	var info waylandOfferInfo
	if len(types) == 0 {
		return info
	}
	if m := preferredFromTypes(types, clipboardTextTypes[:]); m != "" {
		info.formats |= platform.ClipboardText
		info.textMIME = m
	}
	if m := preferredFromTypes(types, clipboardHTMLTypes[:]); m != "" {
		info.formats |= platform.ClipboardHTML
		info.htmlMIME = m
	}
	if m := preferredFromTypes(types, clipboardImageTypes[:]); m != "" {
		info.formats |= platform.ClipboardImage
		info.imageMIME = m
	}
	if m := types[clipboardFileTransfer]; m != "" {
		info.portalMIME = m
		info.formats |= platform.ClipboardFiles
	}
	if m := types[clipboardURIList]; m != "" {
		info.uriListMIME = m
		if info.portalMIME != "" || types[clipboardGnomeFiles] != "" {
			info.formats |= platform.ClipboardFiles
		} else {
			info.formats |= platform.ClipboardFiles | platform.ClipboardURLs
		}
	}
	if m := types[clipboardGnomeFiles]; m != "" {
		info.gnomeMIME = m
		info.formats |= platform.ClipboardFiles
	}
	for _, wire := range types {
		if isWaylandCustomMIME(wire) {
			info.customMIMEs = append(info.customMIMEs, wire)
		}
	}
	if len(info.customMIMEs) > 0 {
		slices.Sort(info.customMIMEs)
		info.formats |= platform.ClipboardCustom
	}
	return info
}

func (info waylandOfferInfo) dragAcceptMIME() string {
	for _, m := range []string{
		info.portalMIME,
		info.uriListMIME,
		info.gnomeMIME,
		info.htmlMIME,
		info.imageMIME,
		info.textMIME,
	} {
		if m != "" {
			return m
		}
	}
	if len(info.customMIMEs) > 0 {
		return info.customMIMEs[0]
	}
	return ""
}

// readLimitedPipe reads from f with optional deadline while enforcing limit via
// platform.ReadLimited (limit < 0 falls back to MaxClipboardImageBytes).
func readLimitedPipe(f *os.File, deadline time.Time, limit int) ([]byte, error) {
	if !deadline.IsZero() {
		if err := f.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}
	if limit < 0 {
		limit = platform.MaxClipboardImageBytes
	}
	return platform.ReadLimited(f, limit)
}

// readLimitedPipeBudget streams chunks from f while enforcing both perLimit and
// a shared atomic byte budget across sibling custom MIME pipes. When the shared
// budget drops below zero, abort is triggered immediately to close sibling fds
// without waiting for all concurrent pipes to reach 16 MiB individually.
func readLimitedPipeBudget(f *os.File, deadline time.Time, perLimit int, remaining *atomic.Int64, abort func()) ([]byte, error) {
	if remaining == nil {
		return readLimitedPipe(f, deadline, perLimit)
	}
	if !deadline.IsZero() {
		if err := f.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}
	if perLimit < 0 {
		perLimit = platform.MaxDataPackageBytes
	}
	var out []byte
	buf := make([]byte, 32<<10)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if remaining.Add(-int64(n)) < 0 {
				if abort != nil {
					abort()
				}
				return nil, platform.ErrDataTooLarge
			}
			if len(out)+n > perLimit {
				if abort != nil {
					abort()
				}
				return nil, platform.ErrDataTooLarge
			}
			out = append(out, buf[:n]...)
		}
		if err != nil {
			if errorsIsEOF(err) {
				if out == nil {
					return []byte{}, nil
				}
				return out, nil
			}
			return nil, err
		}
	}
}

func errorsIsEOF(err error) bool {
	return err == io.EOF
}
