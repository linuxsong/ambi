//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"math"
	"unsafe"
)

// ClipboardCallbacks connects WPEClipboard to the owning Linux platform's
// system clipboard (Wayland wl_data_device or X11 CLIPBOARD selection).
type ClipboardCallbacks struct {
	ReadText  func() (string, bool)
	WriteText func(string)
}

func (m *Manager) attachClipboard() {
	if m == nil || m.rt == nil || m.display == 0 || m.clip != 0 ||
		m.rt.wpeDisplayGetClipboard == nil || m.rt.gSignalConnectData == nil {
		return
	}
	clip := m.rt.wpeDisplayGetClipboard(m.display)
	if clip == 0 || m.closed {
		return
	}
	callbacks.ensureInit()
	callbacks.mu.Lock()
	cbID := callbacks.allocIDLocked()
	callbacks.notifyHandlers[cbID] = func(obj, _ uintptr) {
		m.onWPEClipboardChanged(obj)
	}
	callbacks.mu.Unlock()
	m.clip = clip
	sigID := m.rt.gSignalConnectData(clip, "notify::change-count", callbacks.trampNotify, cbID, 0, 0)
	if sigID == 0 || m.closed || m.clip != clip {
		if sigID != 0 && m.rt.gSignalDisconnect != nil {
			m.rt.gSignalDisconnect(clip, sigID)
		}
		callbacks.mu.Lock()
		delete(callbacks.notifyHandlers, cbID)
		callbacks.mu.Unlock()
		if m.clip == clip {
			m.clip = 0
		}
		return
	}
	m.clipSigID = sigID
	m.clipCBID = cbID
}

func (m *Manager) detachClipboard() {
	if m == nil {
		return
	}
	clip := m.clip
	sigID := m.clipSigID
	cbID := m.clipCBID
	m.clip = 0
	m.clipSigID = 0
	m.clipCBID = 0
	if cbID != 0 {
		callbacks.mu.Lock()
		delete(callbacks.notifyHandlers, cbID)
		callbacks.mu.Unlock()
	}
	if clip != 0 && sigID != 0 && m.rt != nil && m.rt.gSignalDisconnect != nil {
		m.rt.gSignalDisconnect(clip, sigID)
	}
}

func (m *Manager) onWPEClipboardChanged(clip uintptr) {
	if m == nil || m.closed || m.syncingClipboard || m.rt == nil || clip == 0 || clip != m.clip ||
		m.rt.wpeClipboardGetContent == nil || m.clipboard.WriteText == nil {
		return
	}
	lease := m.lease()
	lease.enter()
	defer lease.leave()
	content := m.rt.wpeClipboardGetContent(clip)
	if content == 0 || m.closed {
		return
	}
	text, ok := m.extractClipboardText(content)
	if !ok || m.closed {
		return
	}
	m.clipboard.WriteText(text)
}

func (m *Manager) extractClipboardText(content uintptr) (string, bool) {
	if m == nil || m.rt == nil || content == 0 {
		return "", false
	}
	rt := m.rt
	if rt.wpeClipboardContentGetTxt != nil {
		if ptr := rt.wpeClipboardContentGetTxt(content); ptr != 0 {
			return goString(ptr), true
		}
	}
	if rt.wpeClipboardContentGetB == nil || rt.gBytesGetData == nil {
		return "", false
	}
	for _, mime := range []string{"text/plain;charset=utf-8", "text/plain"} {
		gbytes := rt.wpeClipboardContentGetB(content, mime)
		if gbytes == 0 {
			continue
		}
		var size uintptr
		ptr := rt.gBytesGetData(gbytes, &size)
		if ptr != 0 && size > 0 && size <= uintptr(math.MaxInt) {
			// Borrowed GBytes (transfer none): copy bytes before returning.
			return string(unsafe.Slice((*byte)(cPtr(ptr)), int(size))), true
		}
	}
	return "", false
}

func (m *Manager) setWPEClipboardText(text string, hasText bool) {
	if m == nil || m.closed || m.rt == nil || m.clip == 0 || m.rt.wpeClipboardSetContent == nil {
		return
	}
	lease := m.lease()
	lease.enter()
	defer lease.leave()
	// NULL clears the local clipboard so an unavailable or non-text selection
	// cannot paste a previous WebView's contents.
	var content uintptr
	if hasText && m.rt.wpeClipboardContentNew != nil && m.rt.wpeClipboardContentSetTxt != nil &&
		m.rt.wpeClipboardContentUnref != nil {
		content = m.rt.wpeClipboardContentNew()
		if content != 0 {
			defer m.rt.wpeClipboardContentUnref(content)
			if m.closed {
				return
			}
			m.rt.wpeClipboardContentSetTxt(content, text)
		}
	}
	if m.closed || m.rt == nil || m.clip == 0 || m.rt.wpeClipboardSetContent == nil {
		return
	}
	prev := m.syncingClipboard
	m.syncingClipboard = true
	defer func() { m.syncingClipboard = prev }()
	m.rt.wpeClipboardSetContent(m.clip, content)
}

// syncExternalClipboardToWPE pushes the latest host system clipboard text into
// WPE's local clipboard right before a Paste shortcut or Paste context action.
func (m *Manager) syncExternalClipboardToWPE() {
	if m == nil || m.closed || m.rt == nil || m.clip == 0 || m.clipboard.ReadText == nil {
		return
	}
	lease := m.lease()
	lease.enter()
	defer lease.leave()
	text, ok := m.clipboard.ReadText()
	if m.closed {
		return
	}
	m.setWPEClipboardText(text, ok)
}

// writeClipboardText writes text to both the host system clipboard and WPE's
// local clipboard (used by context-menu actions such as Copy Link Address).
func (m *Manager) writeClipboardText(text string) {
	if m == nil || m.closed {
		return
	}
	lease := m.lease()
	lease.enter()
	defer lease.leave()
	if m.clipboard.WriteText != nil {
		m.clipboard.WriteText(text)
	}
	if m.closed {
		return
	}
	m.setWPEClipboardText(text, true)
}
