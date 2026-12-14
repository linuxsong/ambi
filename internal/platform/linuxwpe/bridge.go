package linuxwpe

import (
	"fmt"
	"strings"
)

// Injected only in the top frame at DOCUMENT_START, before any page script.
// Keep the native sender private and leave the host-to-page callback assignable.
func makePageBridgeScript(nonce string) string {
	return fmt.Sprintf(`(() => {
	const h = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.ambi;
	if (!h) return;
	const post = Function.prototype.call.bind(h.postMessage, h);
	const str = String;
	const origin = window.origin;
	const docOrigin = typeof origin === "string" && origin ? origin : "null";
	const prefix = %q + docOrigin + "\n";
	let onMessage;
	const bridge = Object.freeze({
		postMessage(data) { post(prefix + str(data)); },
		get onMessage() { return onMessage; },
		set onMessage(handler) { onMessage = handler; }
	});
	Object.defineProperty(window, "ambi", { value: bridge, enumerable: true });
})();`, nonce+"\n")
}

// The hex nonce and serialized origin cannot contain newlines. Everything
// after the second newline belongs to the payload, including any newlines.
func parsePageMessage(raw, nonce string, currentURL func() string) (data, origin string, ok bool) {
	sender, rest, ok := strings.Cut(raw, "\n")
	if !ok || nonce == "" || sender != nonce {
		return "", "", false
	}
	origin, data, ok = strings.Cut(rest, "\n")
	if !ok {
		return "", "", false
	}
	// A sandboxed document can have an opaque origin even at an HTTPS URL.
	// Navigation can also change the top-level URL before delivery.
	if origin != "null" && origin != OriginFromURL(currentURL()) {
		origin = "null"
	}
	return data, origin, true
}
