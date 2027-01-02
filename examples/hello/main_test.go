package main

import (
	"testing"

	"github.com/linuxsong/ambi/dev"
)

func TestHelloHeadless(t *testing.T) {
	h := dev.NewHeadless(helloRoot(), dev.WithSize(360, 240))
	defer h.Close()

	node, ok := h.Find("hello")
	if !ok {
		t.Fatal("missing node with ID \"hello\"")
	}
	if got := node.Label(); got != "Hello, World!" {
		t.Fatalf("node label = %q, want %q", got, "Hello, World!")
	}
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected headless errors: %v", errs)
	}
}
