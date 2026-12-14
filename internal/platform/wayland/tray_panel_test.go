package wayland

import (
	"testing"
	"time"
)

func TestWaylandTrayPanelHelpers(t *testing.T) {
	if w, h := normalizeTrayPanelSize(0, 0); w != defaultTrayPanelWidth || h != defaultTrayPanelHeight {
		t.Fatalf("normalizeTrayPanelSize(0,0) = (%v,%v), want (%v,%v)", w, h, defaultTrayPanelWidth, defaultTrayPanelHeight)
	}
	if w, h := normalizeTrayPanelSize(400, -10); w != 400 || h != defaultTrayPanelHeight {
		t.Fatalf("normalizeTrayPanelSize(400,-10) = (%v,%v)", w, h)
	}
	if got := ceilTrayPanelDimension(180.25); got != 181 {
		t.Fatalf("ceilTrayPanelDimension(180.25) = %d, want 181", got)
	}
	if got := ceilTrayPanelDimension(180.0); got != 180 {
		t.Fatalf("ceilTrayPanelDimension(180.0) = %d, want 180", got)
	}
	if got := ceilTrayPanelDimension(0.1); got != 1 {
		t.Fatalf("ceilTrayPanelDimension(0.1) = %d, want 1", got)
	}

	now := time.Now()
	if !shouldConsumeWaylandSuppressToggle(now, now.Add(waylandSuppressToggleWindow), true) {
		t.Fatalf("expected suppress inside window while hidden")
	}
	if shouldConsumeWaylandSuppressToggle(now, now.Add(waylandSuppressToggleWindow), false) {
		t.Fatalf("expected no suppress while panel is still open")
	}
	if shouldConsumeWaylandSuppressToggle(now.Add(waylandSuppressToggleWindow+time.Millisecond), now.Add(waylandSuppressToggleWindow), true) {
		t.Fatalf("expected no suppress after expiry")
	}
}

func TestTrayFocusLossOnlyClearsOwnDeadline(t *testing.T) {
	now := time.Now()
	until := now.Add(waylandSuppressToggleWindow)
	first := trayFocusLoss{&until, until}
	until = until.Add(time.Millisecond)
	second := trayFocusLoss{&until, until}
	first.enter()
	if !shouldConsumeWaylandSuppressToggle(now, until, true) {
		t.Fatal("enter on another seat canceled a newer dismissal")
	}
	second.enter()
	if shouldConsumeWaylandSuppressToggle(now, until, true) {
		t.Fatal("internal transfer suppressed the next toggle")
	}
}
