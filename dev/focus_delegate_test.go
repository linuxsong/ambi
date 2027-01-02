package dev_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessFocusDelegate(t *testing.T) {
	t.Parallel()

	hostRef, innerRef, otherRef, deadRef := core.NewRef(), core.NewRef(), core.NewRef(), core.NewRef()
	neverBound := core.NewRef()
	h := dev.NewHeadless(
		core.Column(
			core.Div().Ref(hostRef).FocusDelegate(innerRef).Style(core.NewStyle().Width(120).Height(60).Build()).Child(
				core.Div().Ref(innerRef).Focusable(true).Style(core.NewStyle().Width(60).Height(30).Build()),
			),
			core.Div().Ref(otherRef).Focusable(true).Style(core.NewStyle().Width(60).Height(30).Build()),
			core.Div().Ref(deadRef).FocusDelegate(neverBound).Style(core.NewStyle().Width(60).Height(30).Build()),
		),
		dev.WithSize(200, 200),
	)
	defer h.Close()

	// Focusing the host lands on the delegated descendant with a visible ring.
	h.Focus(hostRef.NodeID())
	h.Settle()
	if h.FocusedNode() != innerRef.NodeID() || !h.FocusVisible() {
		t.Fatalf("after Focus(host) focus=(%d,%v), want (%d,true)", h.FocusedNode(), h.FocusVisible(), innerRef.NodeID())
	}

	// Hosts are never Tab stops.
	for _, id := range h.FocusOrder() {
		if id == hostRef.NodeID() || id == deadRef.NodeID() {
			t.Fatalf("delegate host %d must not be a Tab stop: %v", id, h.FocusOrder())
		}
	}

	// A failed delegation keeps the current focus.
	h.Focus(otherRef.NodeID())
	h.Settle()
	h.Focus(deadRef.NodeID())
	h.Settle()
	if h.FocusedNode() != otherRef.NodeID() {
		t.Fatalf("failed delegation moved focus to %d, want %d", h.FocusedNode(), otherRef.NodeID())
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}
}
