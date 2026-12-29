package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

// SendKey injects a single raw keyboard event without automatically running a
// frame. Target is ignored; nil, zero-value, and closed handles are safe no-ops.
func (h *Headless) SendKey(ev core.KeyEvent) {
	if h.isNil() {
		return
	}
	h.handle.SendKey(corebridge.KeyInput{
		Key:       string(ev.Key),
		Text:      ev.Text,
		Modifiers: mapCoreModifiers(ev.Modifiers),
		Repeat:    ev.Repeat,
	})
}

// Press combines mods with bitwise OR (defaulting to core.ModifierNone), sends
// a single KeyEvent for key via SendKey, and settles synchronous frame work
// without advancing the manual clock or waiting for background
// Cx.Task/Resource[T] work. Calling Press from a non-settleable context panics;
// use SendKey there instead.
func (h *Headless) Press(key core.KeyName, mods ...core.Modifiers) {
	if h.isNil() {
		return
	}
	var mask core.Modifiers
	for _, m := range mods {
		mask |= m
	}
	h.SendKey(core.KeyEvent{Key: key, Modifiers: mask})
	h.handle.SettleSync()
}

// FocusOrder returns a read-only snapshot copy of the current DFS Tab focus
// order without running a frame. Dead, hidden, and disabled subtrees are
// skipped, and when FullKeyboardAccess is disabled only Tab-eligible controls
// are included.
func (h *Headless) FocusOrder() []core.NodeID {
	if h.isNil() {
		return nil
	}
	raw := h.handle.FocusOrder()
	if len(raw) == 0 {
		return nil
	}
	out := make([]core.NodeID, len(raw))
	for i, id := range raw {
		out[i] = core.NodeID(id)
	}
	return out
}
