//go:build js && wasm

package ui

import (
	"context"
	"errors"
	"testing"
)

func TestImageFileUnsupportedOnWeb(t *testing.T) {
	var pngErr, svgErr error
	v := newView(func(cx *Cx) Element {
		return Div().Row().Child(
			ImageFromSource(ImageFile("assets/photo.png")).
				ID("png").
				Fallback(Text("png-fallback")).
				OnError(func(_ *Cx, err error) { pngErr = err }),
			ImageFromSource(ImageFile("assets/logo.svg")).
				ID("svg").
				Fallback(Text("svg-fallback")).
				OnError(func(_ *Cx, err error) { svgErr = err }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()

	// Simulate browser environment where os.Getwd() fails (empty startup cwd).
	h.Run(func(a *App) {
		a.imagePaths = imagePathBases{}
	})
	h.Settle()

	if !errors.Is(pngErr, ErrUnsupported) {
		t.Fatalf("ImageFile(png) OnError = %v, want ErrUnsupported", pngErr)
	}
	if !errors.Is(svgErr, ErrUnsupported) {
		t.Fatalf("ImageFile(svg) OnError = %v, want ErrUnsupported", svgErr)
	}
	if _, err := readSourceImage(context.Background(), ImageFile("assets/direct.svg")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("readSourceImage(ImageFile) = %v, want ErrUnsupported", err)
	}
}
