package linuxwpe

import (
	"strings"
	"testing"
)

func TestWebViewPageBridgeScript(t *testing.T) {
	script := makePageBridgeScript("abc123")
	for _, part := range []string{
		"const post = Function.prototype.call.bind(h.postMessage, h);",
		"const str = String;",
		"const origin = window.origin;",
		`typeof origin === "string" && origin ? origin : "null"`,
		`"abc123\n" + docOrigin + "\n"`,
		"Object.freeze(",
		"postMessage(data) { post(prefix + str(data)); }",
		"set onMessage(",
		`Object.defineProperty(window, "ambi",`,
	} {
		if !strings.Contains(script, part) {
			t.Errorf("bridge missing %q", part)
		}
	}
}

func TestWebViewPageMessageOrigin(t *testing.T) {
	const origin = "https://example.org:8080"
	const page = origin + "/path?query#hash"
	const payload = "a:b\n你好\n"
	for _, c := range []struct {
		name, docOrigin, currentURL, want string
	}{
		{"port", origin, page, origin},
		{"normalized host", origin, "https://EXAMPLE.org:8080/", origin},
		{"ipv6", "http://[::1]:9000", "http://[::1]:9000/", "http://[::1]:9000"},
		{"default port", "https://example.org", "https://example.org:443/", "https://example.org"},
		{"sandbox", "null", page, "null"},
		{"empty", "", page, "null"},
		{"path in origin", page, page, "null"},
		{"malformed", "https://%", page, "null"},
		{"invalid port", "https://example.org:65536", "https://example.org:65536/", "null"},
		{"navigation", origin, "https://other.org:8080/", "null"},
		{"changed port", origin, "https://example.org:8081/", "null"},
		{"opaque top", origin, "about:blank", "null"},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw := "nonce\n" + c.docOrigin + "\n" + payload
			data, got, ok := parsePageMessage(raw, "nonce", func() string { return c.currentURL })
			if !ok || data != payload || got != c.want {
				t.Fatalf("message = (%q, %q, %t), want (%q, %q, true)", data, got, ok, payload, c.want)
			}
		})
	}
}

func TestWebViewPageMessageEnvelope(t *testing.T) {
	currentURL := func() string {
		t.Fatal("invalid envelopes and opaque documents must not consult the current URL")
		return ""
	}
	for _, raw := range []string{"", "nonce", "nonce\nhttps://example.org", "wrong\nnull\ndata", "nonce-extra\nnull\ndata"} {
		if _, _, ok := parsePageMessage(raw, "nonce", currentURL); ok {
			t.Errorf("accepted malformed or unauthenticated message %q", raw)
		}
	}
	if data, origin, ok := parsePageMessage("nonce\nnull\n", "nonce", currentURL); !ok || data != "" || origin != "null" {
		t.Fatalf("empty payload = (%q, %q, %t)", data, origin, ok)
	}
}
