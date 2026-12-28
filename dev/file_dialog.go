package dev

import (
	"reflect"
	"slices"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// FileDialogRequest records a file dialog invocation captured in Headless mode
// (ADR-083).
type FileDialogRequest struct {
	Kind            string // "open" | "save"
	Title           string
	Multiple        bool
	Directories     bool
	Name            string
	Directory       string
	AllowedSuffixes []string
	ParentWindowID  uint64
}

// PendingFileDialog represents a held file dialog request in Headless mode.
type PendingFileDialog struct {
	handle corebridge.PendingFileDialogHandle
}

func fromBridgeFileDialogRequestDTO(dto corebridge.FileDialogRequestDTO) FileDialogRequest {
	return FileDialogRequest{
		Kind:            dto.Kind,
		Title:           dto.Title,
		Multiple:        dto.Multiple,
		Directories:     dto.Directories,
		Name:            dto.Name,
		Directory:       dto.Directory,
		AllowedSuffixes: slices.Clone(dto.AllowedSuffixes),
		ParentWindowID:  dto.ParentWindowID,
	}
}

func toAnyFileHandles(files []core.FileHandle) []any {
	if len(files) == 0 {
		return nil
	}
	out := make([]any, len(files))
	for i, fh := range files {
		if !isNilFileHandle(fh) {
			out[i] = fh
		}
	}
	return out
}

func closeOneDevFile(h core.FileHandle) (panicVal any, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicVal = r
			panicked = true
		}
	}()
	_ = h.Close()
	return nil, false
}

func isComparableWithoutNaN(val any) bool {
	other := val
	return val == other
}

func closeDevFilesIsolated(files []core.FileHandle, rethrowPanic bool) {
	if len(files) == 0 {
		return
	}
	type fileKey struct {
		typ reflect.Type
		val any
		ptr uintptr
	}
	var seen map[fileKey]struct{}
	var firstPanic any
	hasPanic := false
	for _, fh := range files {
		if isNilFileHandle(fh) {
			continue
		}
		rv := reflect.ValueOf(fh)
		var (
			key    fileKey
			hasKey bool
		)
		if rv.Kind() == reflect.Pointer {
			if rv.Elem().Type().Size() > 0 {
				key = fileKey{typ: rv.Type(), ptr: rv.Pointer()}
				hasKey = true
			}
		} else if rv.Comparable() && isComparableWithoutNaN(fh) {
			key = fileKey{typ: rv.Type(), val: fh}
			hasKey = true
		}
		if hasKey {
			if seen == nil {
				seen = make(map[fileKey]struct{}, len(files))
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
		}
		pv, panicked := closeOneDevFile(fh)
		if panicked && !hasPanic {
			firstPanic = pv
			hasPanic = true
		}
	}
	if rethrowPanic && hasPanic {
		panic(firstPanic)
	}
}

// Request returns a deep-copied snapshot of the held file dialog request.
func (d *PendingFileDialog) Request() FileDialogRequest {
	if d == nil || d.handle == nil {
		return FileDialogRequest{}
	}
	return fromBridgeFileDialogRequestDTO(d.handle.Request())
}

// Canceled reports whether the held dialog has been canceled (via caller context,
// parent/owner window close, owner node unmount, or App close).
func (d *PendingFileDialog) Canceled() bool {
	if d == nil || d.handle == nil {
		return false
	}
	return d.handle.Canceled()
}

// ResolveOpen settles a held OpenFiles request at most once (D4470).
// Returning true transfers ownership of files to core's terminal arbiter.
// Returning false on a duplicate or stale call records a diagnostic error via
// App.OnError and never closes the passed files (caller retains ownership).
func (d *PendingFileDialog) ResolveOpen(files []core.FileHandle, err error) bool {
	if d == nil || d.handle == nil {
		return false
	}
	return d.handle.ResolveOpen(toAnyFileHandles(files), err)
}

// ResolveSave settles a held SaveFile request at most once (D4470).
// Returning true transfers ownership of file to core's terminal arbiter.
// Returning false on a duplicate or stale call records a diagnostic error via
// App.OnError and never closes file (caller retains ownership).
func (d *PendingFileDialog) ResolveSave(file core.FileHandle, err error) bool {
	if d == nil || d.handle == nil {
		return false
	}
	var raw any
	if !isNilFileHandle(file) {
		raw = file
	}
	return d.handle.ResolveSave(raw, err)
}

// CompleteNativeClose simulates the host OS dismissing a held or canceling file
// panel, releasing its modal reservation.
func (d *PendingFileDialog) CompleteNativeClose() {
	if d == nil || d.handle == nil {
		return
	}
	d.handle.CompleteNativeClose()
}

func (h *Headless) fileDialogBridge() corebridge.FileDialogBridge {
	if h.isNil() {
		return nil
	}
	b, _ := h.handle.(corebridge.FileDialogBridge)
	return b
}

// StubOpenFiles enqueues a preset OpenFiles result in FIFO order.
// Ownership of files immediately transfers to Framework-Owned on enqueue;
// files are closed with panic isolation if err != nil, canceled, unconsumed
// when the App closes, or h is nil/closed.
func (h *Headless) StubOpenFiles(files []core.FileHandle, err error) {
	b := h.fileDialogBridge()
	if b == nil {
		closeDevFilesIsolated(files, true)
		return
	}
	b.StubOpenFiles(toAnyFileHandles(files), err)
}

// StubSaveFile enqueues a preset SaveFile result in FIFO order.
// Ownership of file immediately transfers to Framework-Owned on enqueue;
// file is closed with panic isolation if err != nil, canceled, unconsumed
// when the App closes, or h is nil/closed.
func (h *Headless) StubSaveFile(file core.FileHandle, err error) {
	b := h.fileDialogBridge()
	if b == nil {
		if !isNilFileHandle(file) {
			closeDevFilesIsolated([]core.FileHandle{file}, true)
		}
		return
	}
	var raw any
	if !isNilFileHandle(file) {
		raw = file
	}
	b.StubSaveFile(raw, err)
}

// HoldFileDialogs controls whether unstubbed file dialog requests remain open
// in PendingFileDialogs until settled manually.
func (h *Headless) HoldFileDialogs(hold bool) {
	b := h.fileDialogBridge()
	if b == nil {
		return
	}
	b.HoldFileDialogs(hold)
}

// PendingFileDialogs returns a snapshot of currently held file dialogs.
func (h *Headless) PendingFileDialogs() []*PendingFileDialog {
	b := h.fileDialogBridge()
	if b == nil {
		return nil
	}
	raw := b.PendingFileDialogs()
	if len(raw) == 0 {
		return nil
	}
	out := make([]*PendingFileDialog, len(raw))
	for i, item := range raw {
		out[i] = &PendingFileDialog{handle: item}
	}
	return out
}

// FileDialogRequests returns a deep-copied history of file dialog requests
// recorded by the headless app.
func (h *Headless) FileDialogRequests() []FileDialogRequest {
	b := h.fileDialogBridge()
	if b == nil {
		return nil
	}
	raw := b.FileDialogRequests()
	if len(raw) == 0 {
		return nil
	}
	out := make([]FileDialogRequest, len(raw))
	for i, dto := range raw {
		out[i] = fromBridgeFileDialogRequestDTO(dto)
	}
	return out
}

// ClearFileDialogRequests clears the recorded file dialog request history.
func (h *Headless) ClearFileDialogRequests() {
	b := h.fileDialogBridge()
	if b == nil {
		return
	}
	b.ClearFileDialogRequests()
}

// RequestClose simulates a user-initiated window close request (D4472 #4).
// It is ignored while a modal file panel locks this window; otherwise it closes
// the window while preserving ownsApp semantics.
func (h *Headless) RequestClose() {
	if h.isNil() {
		return
	}
	if b, ok := h.handle.(corebridge.WindowCloseBridge); ok {
		b.RequestClose()
	}
}
