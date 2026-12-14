package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestCounter(t *testing.T) {
	w := ui.NewHeadless(&Counter{}, ui.HeadlessOptions{Width: 360, Height: 240})
	defer w.Close()
	for i := 0; i < 3; i++ {
		if err := w.Click("inc"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Click("dec"); err != nil {
		t.Fatal(err)
	}
	var label string
	w.Tree().Walk(func(n *ui.SemNode) {
		if n.Role == "statictext" {
			label = n.Label
		}
	})
	if label != "Count: 2" {
		t.Fatalf("label = %q", label)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
