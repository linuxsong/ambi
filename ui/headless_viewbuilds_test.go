//go:build ambi_metrics

package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/uibridge"
)

func TestViewBuildsCountsRebuilds(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Div() }))
	before := uibridge.ViewBuilds(h)
	if before < 1 {
		t.Fatalf("initial view builds = %d, want at least one", before)
	}
	h.Run(func(app *App) { app.rerenderWindows() })
	if delta := uibridge.ViewBuilds(h) - before; delta != 1 {
		t.Fatalf("view builds after rendering the root again = %d, want 1", delta)
	}
}
