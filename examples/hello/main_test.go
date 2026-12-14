package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestHello(t *testing.T) {
	w := ui.NewHeadless(&Hello{}, ui.HeadlessOptions{Width: 360, Height: 240})
	defer w.Close()
	var label string
	w.Tree().Walk(func(n *ui.SemNode) {
		if n.Role == "statictext" {
			label = n.Label
		}
	})
	if label != "Hello, World!" {
		t.Fatalf("label = %q", label)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
