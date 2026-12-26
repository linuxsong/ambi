package platform

import "slices"

// PasteData carries clipboard content delivered by a native paste gesture
// (for example Cmd+V / Ctrl+V or an edit menu paste action).
type PasteData struct {
	ClipboardData
}

// Clone returns a deep copy of d suitable for retaining beyond a callback.
func (d PasteData) Clone() PasteData {
	out := d.ClipboardData
	out.ImageBytes = slices.Clone(d.ImageBytes)
	out.URLs = slices.Clone(d.URLs)
	out.Files = slices.Clone(d.Files)
	out.Custom = CloneCustomMap(d.Custom)
	return PasteData{ClipboardData: out}
}

// PasteHandler is optionally implemented by a Handler that accepts native
// paste payloads directly instead of reading back from Clipboard after a key
// shortcut. Methods run on the UI thread.
//
// Tier-1 platform contracts (D1200):
//   - macOS: AppKit paste: responder action reading NSPasteboard.
//   - Windows: WM_PASTE or Edit shortcut reading Win32 clipboard formats.
//   - Linux (X11/Wayland): toolkit/app paste shortcut reading selection offers.
//   - Android: View.onTextContextMenuItem(android.R.id.paste) via ClipboardManager.
//   - iOS: UIResponder.paste(_:) via UIPasteboard.
//   - Web: document paste event delivering Text, HTML, URLs, and contract-MIME
//     images (image/png, image/jpeg, image/bmp, image/tiff). Native host file
//     paths (Files) are unsupported on Web.
type PasteHandler interface {
	Paste(data PasteData)
}
