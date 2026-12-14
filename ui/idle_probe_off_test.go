//go:build !ambi_metrics

package ui

import (
	"context"
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/uibridge"
)

func TestIdleProbeDisabledInDefaultBuild(t *testing.T) {
	if idleProbeEnabled || uibridge.IdleProbeAvailable() {
		t.Fatal("the idle probe must not be compiled into default builds")
	}
	if err := uibridge.IdleProbeSetActive(true); !errors.Is(err, uibridge.ErrIdleProbeUnavailable) {
		t.Fatalf("IdleProbeSetActive: %v, want ErrIdleProbeUnavailable", err)
	}
	if _, err := uibridge.IdleProbeQueryAppState(context.Background(), nil); !errors.Is(err, uibridge.ErrIdleProbeUnavailable) {
		t.Fatalf("IdleProbeQueryAppState: %v, want ErrIdleProbeUnavailable", err)
	}
}
