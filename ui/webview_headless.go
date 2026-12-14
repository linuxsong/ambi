package ui

import (
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

type headlessHostPointer struct {
	id string
	ev platform.PointerEvent
}

type headlessHostScroll struct {
	id string
	ev platform.ScrollEvent
}

type headlessHostKey struct {
	id string
	ev platform.KeyEvent
}

type headlessHostIME struct {
	id string
	ev platform.HostIMEEvent
}

// headlessCompositedWindow simulates a composited-host platform window for
// headless tests without changing public APIs. Its fields are accessed only on
// the headless UI thread.
type headlessCompositedWindow struct {
	width, height, scale float32
	supported            bool
	composited           bool
	commitsOnBlur        bool
	consumePointer       bool
	consumeScroll        bool
	consumeKey           bool
	consumeIME           bool

	frames            map[string]platform.HostImage
	commands          map[string][]platform.WebViewCommand
	syncs             [][]platform.HostSpec
	cursors           []platform.Cursor
	textInputs        []*platform.TextInput
	pointers          []headlessHostPointer
	scrolls           []headlessHostScroll
	keys              []headlessHostKey
	imes              []headlessHostIME
	snapshotCalls     int
	frameRequests     int
	supportQueries    int
	compositedQueries int
	closed            bool
}

var (
	_ platform.Window             = (*headlessCompositedWindow)(nil)
	_ platform.HostSupport        = (*headlessCompositedWindow)(nil)
	_ platform.HostCompositing    = (*headlessCompositedWindow)(nil)
	_ platform.HostInputForwarder = (*headlessCompositedWindow)(nil)
)

func newHeadlessCompositedWindow() *headlessCompositedWindow {
	return &headlessCompositedWindow{
		width:          640,
		height:         480,
		scale:          1,
		supported:      true,
		composited:     true,
		consumePointer: true,
		consumeScroll:  true,
		consumeKey:     true,
		consumeIME:     true,
	}
}

func (w *headlessCompositedWindow) Target() platform.SurfaceTarget { return platform.SurfaceTarget{} }
func (w *headlessCompositedWindow) Size() (float32, float32, float32) {
	return w.width, w.height, w.scale
}
func (w *headlessCompositedWindow) SetTitle(string)                   {}
func (w *headlessCompositedWindow) RequestFrame()                     { w.frameRequests++ }
func (w *headlessCompositedWindow) SetCursor(c platform.Cursor)       { w.cursors = append(w.cursors, c) }
func (w *headlessCompositedWindow) CommitsCompositionOnBlur() bool    { return w.commitsOnBlur }
func (w *headlessCompositedWindow) SetKeyCapture(bool)                {}
func (w *headlessCompositedWindow) PublishesAccessibility() bool      { return false }
func (w *headlessCompositedWindow) SetAccessibility(*platform.AXNode) {}
func (w *headlessCompositedWindow) headlessDrivenAnimations() bool    { return true }
func (w *headlessCompositedWindow) Activate()                         {}
func (w *headlessCompositedWindow) Hide()                             {}
func (w *headlessCompositedWindow) Minimize()                         {}
func (w *headlessCompositedWindow) ToggleMaximize()                   {}
func (w *headlessCompositedWindow) Close()                            { w.closed = true }

func (w *headlessCompositedWindow) SetTextInput(ti *platform.TextInput) {
	if ti == nil {
		w.textInputs = append(w.textInputs, nil)
		return
	}
	cp := *ti
	w.textInputs = append(w.textInputs, &cp)
}

func (w *headlessCompositedWindow) SupportsHost(kind platform.HostKind) bool {
	w.supportQueries++
	return w.supported && kind == platform.HostWebView
}

func (w *headlessCompositedWindow) HostIsComposited(kind platform.HostKind) bool {
	w.compositedQueries++
	return w.composited && kind == platform.HostWebView
}

func (w *headlessCompositedWindow) SyncHosts(specs []platform.HostSpec) {
	w.syncs = append(w.syncs, slices.Clone(specs))
}

func (w *headlessCompositedWindow) HostCommand(id string, raw any) error {
	if !w.SupportsHost(platform.HostWebView) {
		return platform.ErrUnsupported
	}
	if cmd, ok := raw.(platform.WebViewCommand); ok {
		if w.commands == nil {
			w.commands = make(map[string][]platform.WebViewCommand)
		}
		w.commands[id] = append(w.commands[id], cmd)
	}
	return nil
}

func (w *headlessCompositedWindow) HostSnapshot(id string) platform.HostImage {
	w.snapshotCalls++
	if w.frames == nil {
		return platform.HostImage{}
	}
	return w.frames[id]
}

func (w *headlessCompositedWindow) HostPointer(id string, ev platform.PointerEvent) bool {
	w.pointers = append(w.pointers, headlessHostPointer{id: id, ev: ev})
	return w.consumePointer
}

func (w *headlessCompositedWindow) HostScroll(id string, ev platform.ScrollEvent) bool {
	w.scrolls = append(w.scrolls, headlessHostScroll{id: id, ev: ev})
	return w.consumeScroll
}

func (w *headlessCompositedWindow) HostKey(id string, ev platform.KeyEvent) bool {
	w.keys = append(w.keys, headlessHostKey{id: id, ev: ev})
	return w.consumeKey
}

func (w *headlessCompositedWindow) HostIME(id string, ev platform.HostIMEEvent) bool {
	w.imes = append(w.imes, headlessHostIME{id: id, ev: ev})
	return w.consumeIME
}

func (w *headlessCompositedWindow) setFrame(id string, img platform.HostImage) {
	if w.frames == nil {
		w.frames = make(map[string]platform.HostImage)
	}
	w.frames[id] = img
}

func (w *headlessCompositedWindow) lastCursor() (platform.Cursor, bool) {
	if len(w.cursors) == 0 {
		return platform.CursorDefault, false
	}
	return w.cursors[len(w.cursors)-1], true
}

func (w *headlessCompositedWindow) lastTextInput() *platform.TextInput {
	if len(w.textInputs) == 0 {
		return nil
	}
	return w.textInputs[len(w.textInputs)-1]
}

func (w *headlessCompositedWindow) resetForwarded() {
	w.pointers = nil
	w.scrolls = nil
	w.keys = nil
	w.imes = nil
}

func (h *Headless) emitHostFrame(id string, img platform.HostImage) {
	h.do(func() {
		full := h.w.resolveHostID(nil, id)
		if cw, ok := h.w.plat.(*headlessCompositedWindow); ok {
			cw.setFrame(full, img)
		} else if img.Pixels != nil {
			h.w.setHeadlessHostSnapshot(full, img.Pixels)
		}
		h.w.hostEvent(full, platform.WebViewEvent{Kind: platform.WebViewEventFrame})
	})
	h.Settle()
}
