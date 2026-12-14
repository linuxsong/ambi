package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestFeedbackPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	const pg = "gallery/page/feedback/"
	if err := w.Click("gallery/nav/feedback"); err != nil {
		t.Fatal(err)
	}
	// Tabs: add, select, close.
	if err := w.Click(pg + "add"); err != nil {
		t.Fatal(err)
	}
	if n := w.Find(pg + "tabs/q4"); n == nil || !n.Selected || w.Find(pg+"panel").Label != "Query 4" {
		t.Fatalf("new tab %+v", n)
	}
	if err := w.Click(pg + "tabs/q4/close"); err != nil {
		t.Fatal(err)
	}
	if w.Find(pg+"tabs/q4") != nil || !w.Find(pg+"tabs/q3").Selected {
		t.Fatal("closing the selected tab")
	}
	// Split: keyboard on the divider.
	w.Focus(pg + "split/sidebar-divider")
	w.Press("right")
	if got := w.Find(pg + "split/sidebar-divider").Value; got != "190" {
		t.Fatalf("divider value %q", got)
	}
	// Progress and toasts.
	if got := w.Find(pg + "bar").Value; got != "0.4" {
		t.Fatalf("progress %q", got)
	}
	w.Scroll("gallery/page", 1000)
	if err := w.Click(pg + "undo"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click("toasts/t1/action"); err != nil || w.Find(pg+"status").Label != "Restored." {
		t.Fatalf("undo: %v", err)
	}
	if err := w.Click(pg + "dialog"); err != nil {
		t.Fatal(err)
	}
	if err := w.Click(pg + "dlg/body/toast"); err != nil || w.Find("toasts/t2") == nil {
		t.Fatalf("toast from dialog: %v", err)
	}
	if err := w.Click("toasts/t2/close"); err != nil || w.Find("toasts/t2") != nil {
		t.Fatalf("dismiss above dialog: %v", err)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestFeedbackWorkbench(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 1200})
	defer w.Close()
	must(t, w.Click("gallery/nav/feedback"))
	const id = "gallery/page/feedback/workbench"
	if w.Find(id) == nil {
		t.Fatal("missing workbench")
	}
	box := w.Find(id).Bounds
	check := func(sessions, changes float32) {
		t.Helper()
		x, y, height := box[0]+1, box[1]+1, box[3]-2 // inside the border
		chat := box[2] - 2 - sessions - changes - 2*6
		for _, part := range []struct {
			id    string
			width float32
		}{{"sessions", sessions}, {"sessions-divider", 6}, {"chat", chat}, {"chat-divider", 6}, {"changes", changes}} {
			n := w.Find(id + "/" + part.id)
			want := [4]float32{x, y, part.width, height}
			if n == nil || n.Bounds != want {
				t.Fatalf("%s: got %+v, want bounds %v", part.id, n, want)
			}
			x += part.width
		}
	}
	drag := func(divider string, dx float32) {
		b := w.Find(id + "/" + divider).Bounds
		x, y := b[0]+b[2]/2, b[1]+b[3]/2
		w.Drag(x, y, x+dx, y)
	}
	check(140, 160)
	drag("sessions-divider", 20)
	check(160, 160)
	drag("chat-divider", -30)
	check(160, 190)
	w.Focus(id + "/chat-divider")
	must(t, w.Press("enter"))
	n := w.Find(id + "/chat-divider")
	if n == nil || n.Value != "0" || n.Bounds[0]+n.Bounds[2] != box[0]+box[2]-1 {
		t.Fatalf("collapsed Changes divider: %+v", n)
	}
	must(t, w.Press("enter"))
	check(160, 190)
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestFeedbackInfoBars(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	const pg = "gallery/page/feedback/"
	must(t, w.Click("gallery/nav/feedback"))
	for _, tc := range []struct {
		id, role, label string
	}{
		{"info-bar-info", string(ui.RoleStatus), "Maintenance"},
		{"info-bar-success", string(ui.RoleStatus), "Connected"},
		{"info-bar-warning", string(ui.RoleStatus), "Disk almost full"},
		{"info-bar-error", string(ui.RoleAlert), "Sync failed"},
	} {
		n := w.Find(pg + tc.id)
		if n == nil || n.Role != tc.role || n.Label != tc.label {
			t.Fatalf("%s = %+v, want role=%q label=%q", tc.id, n, tc.role, tc.label)
		}
	}
	w.Scroll("gallery/page", 2000)
	must(t, w.Click(pg+"info-bar-error/action"))
	if got := w.Find(pg + "infobar-status").Label; got != "Retried sync." {
		t.Fatalf("error action status = %q", got)
	}
	must(t, w.Click(pg+"info-bar-warning/action"))
	if got := w.Find(pg + "infobar-status").Label; got != "Inspected warning." {
		t.Fatalf("warning action status = %q", got)
	}
	must(t, w.Click(pg+"info-bar-warning/close"))
	if w.Find(pg+"info-bar-warning") != nil || w.Find(pg+"show-warning-bar") == nil {
		t.Fatalf("warning bar did not close cleanly: bar=%+v btn=%+v", w.Find(pg+"info-bar-warning"), w.Find(pg+"show-warning-bar"))
	}
	must(t, w.Click(pg+"show-warning-bar"))
	if w.Find(pg+"info-bar-warning") == nil {
		t.Fatal("warning bar did not reappear")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
