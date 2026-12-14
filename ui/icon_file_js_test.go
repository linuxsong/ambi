//go:build js && wasm

package ui

import (
	"errors"
	"testing"
)

func TestIconFromSVGFileUnsupportedOnWeb(t *testing.T) {
	var onErr error
	var appErr error
	showFallback := false
	v := newView(func(cx *Cx) Element {
		kids := []Element{
			Icon(IconFromSVGFile("assets/icon.svg")).OnError(func(_ *Cx, err error) { onErr = err }),
		}
		if showFallback {
			kids = append(kids, Icon(IconFromSVGFile("assets/fallback.svg")))
		}
		return Div().Row().Child(kids...)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 60})
	defer h.Close()
	if !errors.Is(onErr, ErrUnsupported) {
		t.Fatalf("IconElement.OnError = %v, want ErrUnsupported", onErr)
	}

	h.Run(func(a *App) {
		a.OnError(func(err error) { appErr = err })
	})
	update(h, v, func() { showFallback = true })
	h.Settle()

	if !errors.Is(appErr, ErrUnsupported) {
		t.Fatalf("App.OnError fallback = %v, want ErrUnsupported", appErr)
	}
}
