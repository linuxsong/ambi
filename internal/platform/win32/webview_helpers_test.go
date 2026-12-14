package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebViewOrigin(t *testing.T) {
	for source, want := range map[string]string{
		"https://EXAMPLE.com:443/a?b#c": "https://example.com",
		"http://example.com:80/":        "http://example.com",
		"http://127.0.0.1:8080/page":    "http://127.0.0.1:8080",
		"https://[::1]:8080/a":          "https://[::1]:8080",
		"https://[::1]/a":               "https://[::1]",
		"https://user@EXAMPLE.com/a":    "https://example.com",
		"https://example.com:%":         "null",
		"https://example.com:65536/":    "null",
		"http:///missing-host":          "null",
		"file:///tmp/page.html":         "null",
		"about:blank":                   "null",
		"data:text/plain,test":          "null",
		"":                              "null",
	} {
		if got := webViewOrigin(source); got != want {
			t.Errorf("webViewOrigin(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestWebViewOpaqueNavigationKey(t *testing.T) {
	for _, raw := range []string{"file:///tmp/page.html", "about:blank", "data:text/plain,test", "https://example.com:%"} {
		if got := webNavigationKey(raw); got != raw {
			t.Errorf("webNavigationKey(%q) = %q, want original URL", raw, got)
		}
	}
}

func TestWebViewBounds(t *testing.T) {
	got := webViewBounds(platform.Rect{X: -0.5, Y: 4, W: 20, H: 6}, 1.5)
	want := rect{left: -1, top: 6, right: 29, bottom: 15}
	if got != want {
		t.Fatalf("bounds = %+v, want %+v", got, want)
	}
}

func TestWebViewPlacement(t *testing.T) {
	area := platform.Rect{X: 9.5, Y: 19.5, W: 120, H: 100}
	clip := platform.Rect{X: 30, Y: 20, W: 80, H: 60}
	container, bounds := webViewPlacement(area, clip, 1.5)
	if want := (rect{45, 30, 165, 120}); container != want {
		t.Errorf("container = %v, want %v", container, want)
	}
	if want := (rect{-31, -1, 149, 149}); bounds != want {
		t.Errorf("controller Bounds = %v, want %v", bounds, want)
	}
}

func TestWebViewNavigationRecovery(t *testing.T) {
	n := webNavigation{source: "https://example.com/old"}
	n.start("https://example.com/new")
	n.started(42, n.pending)
	n.settled(41)
	if got := n.resumeURL(); got != n.pending || got != "https://example.com/new" {
		t.Fatalf("interrupted navigation resumes %q", got)
	}
	n.source = "https://example.com/redirect"
	n.settled(42)
	if got := n.resumeURL(); got != n.source {
		t.Fatalf("committed navigation resumes %q", got)
	}
}

func TestWebViewOverlappingNavigation(t *testing.T) {
	const target = "https://example.com/new"
	for _, first := range []string{"https://example.com/old", target} {
		n := webNavigation{source: "https://example.com/initial"}
		n.start(first)
		n.start(target)
		n.started(41, first)
		n.settled(41)
		if n.resumeURL() != target {
			t.Fatalf("cancellation of %q lost pending URL: %+v", first, n)
		}
		n.started(42, target)
		n.settled(41)
		if n.pending != target {
			t.Fatal("late completion settled the wrong command")
		}
		n.settled(42)
		if n.pending != "" {
			t.Fatal("matching completion did not settle navigation")
		}
	}
	var n webNavigation
	n.start("https://example.com/old")
	n.start("https://EXAMPLE.com:443")
	n.started(42, "https://example.com/")
	n.settled(42)
	if n.pending != "" {
		t.Fatal("coalesced start with normalized URL did not settle")
	}
}
