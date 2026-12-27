package dev

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"reflect"
	"slices"
	"sync/atomic"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// maxVirtualClipboardBytes mirrors the 16 MiB package-level cap for virtual
// headless clipboard file snapshots.
const maxVirtualClipboardBytes = 16 << 20

type headlessClipboardFile struct {
	name     string
	mimeType string
	data     []byte
	closed   atomic.Bool
}

func (f *headlessClipboardFile) Name() string     { return f.name }
func (f *headlessClipboardFile) MIMEType() string { return f.mimeType }
func (f *headlessClipboardFile) Size() int64      { return int64(len(f.data)) }
func (f *headlessClipboardFile) Path() string     { return "" }

func (f *headlessClipboardFile) OpenRead() (io.ReadCloser, error) {
	if f.closed.Load() {
		return nil, fs.ErrClosed
	}
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func (f *headlessClipboardFile) OpenWrite() (io.WriteCloser, error) {
	if f.closed.Load() {
		return nil, fs.ErrClosed
	}
	return nil, core.ErrUnsupported
}

func (f *headlessClipboardFile) Close() error {
	f.closed.Store(true)
	return nil
}

func isNilFileHandle(h core.FileHandle) bool {
	if h == nil {
		return true
	}
	rv := reflect.ValueOf(h)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func readVirtualFileBounded(h core.FileHandle, remaining int) ([]byte, error) {
	rc, err := h.OpenRead()
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, int64(remaining)+1))
	closeErr := rc.Close()
	if readErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(data) > remaining {
		return nil, core.ErrDataTooLarge
	}
	return data, nil
}

func cloneCustomMap(src map[string][]byte) map[string][]byte {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string][]byte, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}

func toBridgeClipboardDTO(pkg core.DataPackage) (corebridge.ClipboardDataDTO, error) {
	dto := corebridge.ClipboardDataDTO{
		Text:      pkg.Text,
		HasText:   pkg.Formats()&core.DataFormatText != 0,
		HTML:      pkg.HTML,
		Image:     pkg.Image,
		URLs:      slices.Clone(pkg.URLs),
		Custom:    cloneCustomMap(pkg.Custom),
		Sensitive: pkg.Sensitive,
	}
	virtualTotal := 0
	for _, fh := range pkg.Files {
		if isNilFileHandle(fh) {
			continue
		}
		if p := fh.Path(); p != "" {
			dto.Files = append(dto.Files, corebridge.ClipboardFileDTO{Path: p})
			continue
		}
		data, err := readVirtualFileBounded(fh, maxVirtualClipboardBytes-virtualTotal)
		if err != nil {
			return corebridge.ClipboardDataDTO{}, err
		}
		virtualTotal += len(data)
		dto.Files = append(dto.Files, corebridge.ClipboardFileDTO{
			Name:     fh.Name(),
			MIMEType: fh.MIMEType(),
			Data:     data,
		})
	}
	return dto, nil
}

func fromBridgeClipboardDTO(dto corebridge.ClipboardDataDTO) core.DataPackage {
	var pkg core.DataPackage
	if dto.HasText || dto.Text != "" {
		pkg = core.TextPackage(dto.Text)
	}
	pkg.HTML = dto.HTML
	pkg.Image = dto.Image
	pkg.URLs = slices.Clone(dto.URLs)
	pkg.Custom = cloneCustomMap(dto.Custom)
	pkg.Sensitive = dto.Sensitive
	if len(dto.Files) > 0 {
		files := make([]core.FileHandle, len(dto.Files))
		for i, f := range dto.Files {
			if f.Path != "" {
				files[i] = core.LocalFile(f.Path)
				continue
			}
			files[i] = &headlessClipboardFile{
				name:     f.Name,
				mimeType: f.MIMEType,
				data:     slices.Clone(f.Data),
			}
		}
		pkg.Files = files
	}
	return pkg
}

// SetClipboardText simulates an external application writing plain UTF-8 text
// (including empty text) to the clipboard, clearing ownership and notifying
// App.OnClipboardChange subscribers. It returns validation errors such as
// core.ErrDataTooLarge, or an error for nil/zero-value/closed handles.
func (h *Headless) SetClipboardText(text string) error {
	if h.isNil() {
		return errNilHeadless
	}
	return h.handle.SetClipboardData(corebridge.ClipboardDataDTO{
		Text:    text,
		HasText: true,
	})
}

// SetClipboardData simulates an external application writing a multi-format
// DataPackage to the clipboard, clearing ownership and notifying
// App.OnClipboardChange subscribers. Callers retain ownership of any FileHandle
// passed in pkg.Files.
func (h *Headless) SetClipboardData(pkg core.DataPackage) error {
	if h.isNil() {
		return errNilHeadless
	}
	dto, err := toBridgeClipboardDTO(pkg)
	if err != nil {
		return err
	}
	return h.handle.SetClipboardData(dto)
}

// ClipboardData returns a deep-copied snapshot of the current confirmed
// headless clipboard contents. Callers own any FileHandle returned in Files
// and should call Close when finished.
func (h *Headless) ClipboardData() core.DataPackage {
	if h.isNil() {
		return core.DataPackage{}
	}
	return fromBridgeClipboardDTO(h.handle.ClipboardData())
}

// ClearClipboard simulates an external application clearing the clipboard,
// clearing ownership and notifying App.OnClipboardChange subscribers.
func (h *Headless) ClearClipboard() {
	if h.isNil() {
		return
	}
	h.handle.ClearClipboardExternal()
}

// SetClipboardWriteError injects a synchronous write/clear error returned by
// subsequent headless WriteClipboard and ClearClipboard calls. Pass nil to
// clear the injected error.
func (h *Headless) SetClipboardWriteError(err error) {
	if h.isNil() {
		return
	}
	h.handle.SetClipboardWriteError(err)
}

// SetAsyncClipboardMode toggles simulated AsyncClipboard semantics (such as Web
// deferred write settlement) on the headless clipboard.
func (h *Headless) SetAsyncClipboardMode(enabled bool) {
	if h.isNil() {
		return
	}
	h.handle.EnableAsyncClipboardMode(enabled)
}

// SettleAsyncClipboardWrite settles the oldest pending asynchronous clipboard
// write or clear with err (nil for success). It returns false when no pending
// async write exists or h is nil/closed.
func (h *Headless) SettleAsyncClipboardWrite(err error) bool {
	if h.isNil() {
		return false
	}
	return h.handle.SettleAsyncClipboardWrite(err)
}
