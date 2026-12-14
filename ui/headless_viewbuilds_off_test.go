//go:build !ambi_metrics

package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/uibridge"
)

func TestViewBuildsDisabledInDefaultBuild(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Div() }))
	if got := uibridge.ViewBuilds(h); got != -1 {
		t.Fatalf("default build registered the view build probe: got %d, want -1", got)
	}
}
