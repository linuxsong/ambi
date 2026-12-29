//go:build js && wasm

package netimage_test

import (
	"errors"
	"image/color"
	"io/fs"
	"net/http"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/netimage"
)

func TestWasmDefaultTransportHostPolicyFailClosed(t *testing.T) {
	// 1. Default transport on js/wasm rejects HostPolicyPublicOnly and unknown
	// non-zero HostPolicy values fail-fast with core.ErrUnsupported.
	for _, policy := range []netimage.HostPolicy{netimage.HostPolicyPublicOnly, netimage.HostPolicy(77)} {
		l := netimage.New(netimage.Options{HostPolicy: policy})
		// Invalid URL still fails earlier with fs.ErrInvalid (strict LoadRequest order).
		if _, err := l.Load(t.Context(), "ftp://example.com/a.png"); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("policy=%v invalid URL err = %v, want fs.ErrInvalid", policy, err)
		}
		// Valid URL fails fast with core.ErrUnsupported (0 fetch, 0 slot, 0 cache).
		if _, err := l.Load(t.Context(), "https://cdn.example.com/a.png"); !errors.Is(err, core.ErrUnsupported) {
			t.Fatalf("policy=%v default transport err = %v, want core.ErrUnsupported", policy, err)
		}
		l.Close()
	}

	// 2. Custom Options.Transport != nil is accepted symmetrically under HostPolicyPublicOnly,
	// omits User-Agent and js.fetch:redirect, and sets js.fetch:mode=cors & js.fetch:credentials=omit.
	pngBytes := encodeTestPNG(t, 2, 2, color.RGBA{R: 11, G: 22, B: 33, A: 255})
	var captured http.Header
	lCustom := netimage.New(netimage.Options{
		HostPolicy: netimage.HostPolicyPublicOnly,
		UserAgent:  "must-not-be-sent-on-wasm/1",
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = r.Header.Clone()
			return okImageResponse(r, pngBytes, "no-store"), nil
		}),
	})
	defer lCustom.Close()

	img, err := lCustom.Load(t.Context(), "https://cdn.example.com/ok.png")
	if err != nil {
		t.Fatalf("custom transport on js/wasm err = %v", err)
	}
	if w, h := img.Size(); w != 2 || h != 2 {
		t.Fatalf("image size = %dx%d, want 2x2", w, h)
	}
	if got := captured.Get("User-Agent"); got != "" {
		t.Fatalf("js/wasm must not set User-Agent, got %q", got)
	}
	if got := captured.Get("js.fetch:redirect"); got != "" {
		t.Fatalf("js/wasm must not set js.fetch:redirect, got %q", got)
	}
	if got := captured.Get("js.fetch:mode"); got != "cors" {
		t.Fatalf("js.fetch:mode = %q, want cors", got)
	}
	if got := captured.Get("js.fetch:credentials"); got != "omit" {
		t.Fatalf("js.fetch:credentials = %q, want omit", got)
	}
}
