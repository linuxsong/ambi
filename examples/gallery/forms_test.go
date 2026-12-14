package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestFormsPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const pg = "gallery/page/forms/"
	must(w.Click("gallery/nav/forms"))
	secProfile := w.Find(pg + "sec-profile")
	secSub := w.Find(pg + "sec-subscription")
	if secProfile == nil || secProfile.Role != "heading" || secProfile.Label != "Profile" ||
		secSub == nil || secSub.Role != "heading" || secSub.Label != "Subscription" ||
		secProfile.Bounds[1] >= secSub.Bounds[1] {
		t.Fatalf("section headers: profile=%+v sub=%+v", secProfile, secSub)
	}
	if n := w.Find(pg + "name"); n.Label != "Name" || !n.Required || n.Description != "Shown on your profile." {
		t.Fatalf("name field %+v", n)
	}
	must(w.Click(pg + "email"))
	w.Type("ada")
	if n := w.Find(pg + "email"); !n.Invalid || n.Description != "Enter an address like name@example.com" {
		t.Fatalf("invalid email %+v", n)
	}
	must(w.Click(pg + "zoom/double-size"))
	if n := w.Find(pg + "zoom/double-size"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("zoom double-size %+v", n)
	}
	if n := w.Find(pg + "zoom"); n == nil || n.Description != "Value is 200% (enum distinct from radio IDs)." {
		t.Fatalf("zoom group %+v", n)
	}

	// The "select all" checkbox is mixed while some options are checked.
	if n := w.Find(pg + "notify-all"); !n.Mixed {
		t.Fatalf("notify-all %+v", n)
	}
	must(w.Click(pg + "notify-all"))
	for _, id := range []string{"notify-all", "notify-email", "notify-push", "notify-sms"} {
		if n := w.Find(pg + id); n.Mixed || n.Checked == nil || !*n.Checked {
			t.Fatalf("after checking all: %s %+v", id, n)
		}
	}
	must(w.Click(pg + "notify-push"))
	if n := w.Find(pg + "notify-all"); !n.Mixed {
		t.Fatalf("notify-all after unchecking one %+v", n)
	}

	w.Focus(pg + "period/week")
	must(w.Press("right"))
	if got := w.Find(pg + "period-value").Label; got != "Showing one month" {
		t.Fatalf("period %q", got)
	}
	must(w.Scroll("gallery/page", 200))
	must(w.Click(pg + "style/bold"))
	if styleGrp := w.Find(pg + "style"); styleGrp == nil || styleGrp.Role != string(ui.RoleGroup) {
		t.Fatalf("style group %+v", styleGrp)
	}
	if n := w.Find(pg + "style/bold"); n.Role != string(ui.RoleButton) || n.Checked == nil || !*n.Checked {
		t.Fatalf("bold %+v", n)
	}
	must(w.Press("right"))
	if n := w.Find(pg + "style/italic"); w.Focused() != pg+"style/italic" || n.Checked == nil || *n.Checked {
		t.Fatalf("arrow moved to italic without toggling: focus=%q italic=%+v", w.Focused(), n)
	}
	must(w.Press("space"))
	if n := w.Find(pg + "style/italic"); n.Checked == nil || !*n.Checked {
		t.Fatalf("space toggled italic: %+v", n)
	}
	must(w.Press("tab"))
	if w.Focused() != pg+"booking-input/month" {
		t.Fatalf("single Tab stop out of style segmented = %q, want %q", w.Focused(), pg+"booking-input/month")
	}

	// Pickers.
	must(w.Scroll("gallery/page", 650))
	must(w.Click(pg + "language"))
	w.Type("ru")
	must(w.Press("down"))
	must(w.Press("enter"))
	w.Focus(pg + "price")
	must(w.Press("up"))
	if got := w.Find(pg + "pickers-value").Label; got != "Germany · Ruby · $20.00" {
		t.Fatalf("pickers %q", got)
	}

	// The edit dialog: Save is disabled while the name is empty, Enter
	// saves and the focus returns to the button.
	must(w.Click(pg + "edit"))
	if got := w.Focused(); got != pg+"rename/body/name" {
		t.Fatalf("dialog focus %q", got)
	}
	if n := w.Find(pg + "rename/confirm"); !n.Disabled {
		t.Fatalf("save %+v", n)
	}
	w.Type("Grace")
	must(w.Press("enter"))
	if w.Find(pg+"rename") != nil || w.Find(pg+"name").Value != "Grace" || w.Focused() != pg+"edit" {
		t.Fatalf("after save: name %q, focus %q", w.Find(pg+"name").Value, w.Focused())
	}
	if got := w.Find(pg + "dialog-status").Label; got != "Saved the name." {
		t.Fatalf("status %q", got)
	}

	// The destructive alert dialog focuses Cancel; Escape cancels.
	must(w.Click(pg + "delete"))
	if n := w.Find(pg + "confirm-delete"); n == nil || n.Role != "alertdialog" || w.Focused() != pg+"confirm-delete/cancel" {
		t.Fatalf("alert %+v, focus %q", n, w.Focused())
	}
	must(w.Press("escape"))
	if w.Find(pg+"confirm-delete") != nil || w.Find(pg+"dialog-status").Label != "Kept the account." {
		t.Fatal("escape did not cancel")
	}
	must(w.Click(pg + "delete"))
	must(w.Click(pg + "confirm-delete/confirm"))
	if got := w.Find(pg + "dialog-status").Label; got != "Deleted the account." {
		t.Fatalf("status %q", got)
	}

	// The three-button unsaved changes dialog ("Save / Don't Save / Cancel").
	must(w.Click(pg + "unsaved"))
	if w.Find(pg+"unsaved-changes/confirm") == nil ||
		w.Find(pg+"unsaved-changes/secondary") == nil ||
		w.Find(pg+"unsaved-changes/cancel") == nil ||
		w.Focused() != pg+"unsaved-changes/confirm" {
		t.Fatalf("unsaved dialog focus=%q", w.Focused())
	}
	must(w.Click(pg + "unsaved-changes/secondary"))
	if w.Find(pg+"unsaved-changes") != nil || w.Find(pg+"dialog-status").Label != "Discarded the draft." || w.Focused() != pg+"unsaved" {
		t.Fatalf("after Don't Save: status=%q focus=%q", w.Find(pg+"dialog-status").Label, w.Focused())
	}
	must(w.Click(pg + "unsaved"))
	w.ClickAt(10, 10)
	if w.Find(pg+"unsaved-changes") != nil || w.Find(pg+"dialog-status").Label != "Kept editing the draft." {
		t.Fatalf("after backdrop click: status=%q", w.Find(pg+"dialog-status").Label)
	}

	w.Focus(pg + "filter-languages")
	w.Type("ja")
	if got := w.Find(pg + "filtered-languages").Label; got != "Java, JavaScript" {
		t.Fatalf("filtered languages %q", got)
	}
	must(w.Press("escape"))
	if got := w.Find(pg + "filter-languages").Value; got != "" {
		t.Fatalf("filter after clearing %q", got)
	}
	w.Focus(pg + "search-countries")
	w.Type("united")
	w.Settle()
	if n := w.Find(pg + "search-countries"); n.Role != "searchbox" || n.Label != "Search countries" ||
		n.Expanded == nil || !*n.Expanded || len(n.Options) != 2 {
		t.Fatalf("country suggestions %+v", n)
	}
	must(w.Press("down"))
	must(w.Press("enter"))
	if got := w.Find(pg + "search-status").Label; got != `Submitted "United Kingdom"` {
		t.Fatalf("country submission %q", got)
	}

	must(w.Scroll("gallery/page", 2000))
	if n := w.Find(pg + "highlight-color"); n == nil || n.Value != "" || n.ValueText != "Automatic" {
		t.Fatalf("highlight color initial semantic = %+v", n)
	}
	must(w.Click(pg + "highlight-color"))
	must(w.Click(pg + "highlight-color/popover/picker/swatches/swatch-1"))
	must(w.Press("escape"))
	if n := w.Find(pg + "highlight-color"); n == nil || n.Value != "#16a34aff" {
		t.Fatalf("highlight color after swatch = %+v", n)
	}
	must(w.Click(pg + "highlight-color/clear"))
	if n := w.Find(pg + "highlight-color"); n == nil || n.Value != "" || w.Find(pg+"highlight-color/popover") != nil {
		t.Fatalf("highlight color after clear = %+v", n)
	}
	w.Focus(pg + "inline-color/hue")
	must(w.Press("right"))
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
