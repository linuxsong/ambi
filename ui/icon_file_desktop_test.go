//go:build !js || !wasm

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/svg"
)

func TestIconFromSVGFileDesktop(t *testing.T) {
	dir := t.TempDir()
	goodPath := filepath.Join(dir, "good.svg")
	if err := os.WriteFile(goodPath, []byte(`<svg viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16" fill="black"/></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid local SVG file loads asynchronously and renders masks.
	missingPath := filepath.Join(dir, "missing.svg")
	oversizedPath := filepath.Join(dir, "oversized.svg")
	pad := strings.Repeat("a", svg.DefaultMaxBytes)
	if err := os.WriteFile(oversizedPath, []byte(`<svg><!--`+pad+`--></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}

	var missErr, overErr error
	ver := "1"
	v := newView(func(cx *Cx) Element {
		return Div().Row().Child(
			Icon(IconFromSVGFile(goodPath)).FontSize(24),
			Icon(IconFromSVGFile(missingPath).WithVersion(ver)).OnError(func(_ *Cx, err error) { missErr = err }),
			Icon(IconFromSVGFile(oversizedPath)).OnError(func(_ *Cx, err error) { overErr = err }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 60})
	defer h.Close()
	h.Settle()

	if len(sceneOf(h).Masks) == 0 {
		t.Fatal("good local SVG file rendered zero masks")
	}
	if !errors.Is(missErr, os.ErrNotExist) {
		t.Fatalf("missing SVG file err = %v, want os.ErrNotExist", missErr)
	}
	if !errors.Is(overErr, svg.ErrTooLarge) {
		t.Fatalf("oversized SVG file err = %v, want svg.ErrTooLarge", overErr)
	}

	// Write missing.svg and bump version: reloads and clears failure cleanly.
	if err := os.WriteFile(missingPath, []byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/></svg>`), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeMasks := len(sceneOf(h).Masks)
	update(h, v, func() { ver = "2" })
	h.Settle()
	if after := len(sceneOf(h).Masks); after <= beforeMasks {
		t.Fatalf("expected repaired file after WithVersion to emit extra mask: before=%d after=%d", beforeMasks, after)
	}
}
