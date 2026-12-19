package ui

import (
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

func TestButtonContentRenderingSemanticsAndStates(t *testing.T) {
	var mode string
	var content Element
	var text string
	var label string
	var loading bool
	var withIcon bool
	var withMenu bool
	var checked bool
	var clicks, toggles, actionCalls int
	act := NewAction("button.content.run", Interact)

	v := newView(func(*Cx) Element {
		btn := Button("action", text).
			OnClick(func(*Cx) { clicks++ }).
			Action(act).
			Checked(checked).
			OnToggle(func(_ *Cx, next bool) { toggles++; checked = next }).
			Loading(loading).
			Content(content)
		if label != "" {
			btn.Label(label)
		}
		if withIcon {
			btn.Icon(IconSave)
		}
		if withMenu {
			btn.Menu(MenuItem{ID: "opt", Title: "Option"})
		}
		return Div().ID("root").On(act.Handle(func(*Cx) error { actionCalls++; return nil })).Child(btn)
	})

	compound := Row(
		Icon(IconFile).Shrink(0),
		Column(
			Text("Deploy Service").ID("title").Bold(),
			Text("Staging cluster").ID("subtitle").FontSize(11),
		).Gap(2),
		Text("NEW").ID("badge").FontSize(10).PaddingX(4).Radius(4).Background(blue).TextColor(White),
		Text("⌘K").ID("hint").FontSize(10).TextColor(RGB(0x666666)),
	).Gap(8)

	content = compound
	text = "Deploy"
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	node := presentedNode(h, "root/action")
	if node.bounds.Height <= LightTheme().ControlHeight {
		t.Fatalf("multi-line Button.Content height = %g, want > %g", node.bounds.Height, LightTheme().ControlHeight)
	}
	sem := h.Find("root/action")
	if sem == nil || sem.Role != string(RoleButton) || sem.Label != "Deploy" || len(sem.Children) != 0 {
		t.Fatalf("Button.Content semantics = %+v, want RoleButton labeled Deploy with 0 semantic children", sem)
	}
	if !node.children[0].presentational {
		t.Fatal("Button.Content wrapper is not marked presentational")
	}

	// Verify implicit label collection when text and Label are empty.
	update(h, v, func() { text = ""; label = ""; content = Row(Text("Upload"), Text("2 files")) })
	if sem = h.Find("root/action"); sem.Label != "Upload 2 files" {
		t.Fatalf("implicit label from Content = %q, want %q", sem.Label, "Upload 2 files")
	}

	// Loading with empty text/Label keeps visible Content text while still filtering caller-hidden text.
	update(h, v, func() {
		loading = true
		content = Row(
			Text("Upload"),
			Text("Hidden").Opacity(0),
			Div().Opacity(0).Child(Text("Secret")),
		)
	})
	if sem = h.Find("root/action"); !sem.Busy || sem.Label != "Upload" {
		t.Fatalf("loading implicit label = %q (busy=%v), want %q (busy=true)", sem.Label, sem.Busy, "Upload")
	}
	update(h, v, func() { loading = false })

	// Explicit Label overrides collected text.
	update(h, v, func() { label = "Custom action" })
	if sem = h.Find("root/action"); sem.Label != "Custom action" {
		t.Fatalf("explicit Label = %q, want %q", sem.Label, "Custom action")
	}

	// Click toggles checked state and fires OnClick / Action.
	must(t, h.Click("root/action"))
	if toggles != 1 || !checked || (clicks+actionCalls) == 0 {
		t.Fatalf("click behavior: clicks=%d actionCalls=%d toggles=%d checked=%v", clicks, actionCalls, toggles, checked)
	}

	// Loading with both Icon and Content uses overlay spinner as last child with decorationButtonSpinner.
	update(h, v, func() { withIcon = true; loading = true; content = compound; label = "Deploy" })
	btnNode := presentedNode(h, "root/action")
	if !btnNode.isBusy() || len(btnNode.children) < 2 || btnNode.children[len(btnNode.children)-1].decoration != decorationButtonSpinner {
		t.Fatalf("loading Button.Content with Icon missing overlay spinner: busy=%v children=%d lastDec=%v",
			btnNode.isBusy(), len(btnNode.children), btnNode.children[len(btnNode.children)-1].decoration)
	}
	if btnNode.children[0].style.opacity != 0 {
		t.Fatalf("loading Button.Content wrapper opacity = %g, want 0", btnNode.children[0].style.opacity)
	}

	// Menu button with Content still opens its popup menu and shows chevron when text != "".
	update(h, v, func() { loading = false; withMenu = true; text = "More"; label = "" })
	btnNode = presentedNode(h, "root/action")
	if len(btnNode.children) != 2 || btnNode.children[1].builtInIcon() != IconChevronDown {
		t.Fatalf("menu Button.Content missing chevron: children=%d", len(btnNode.children))
	}
	must(t, h.Click("root/action"))
	if h.Find("root/action/menu") == nil {
		t.Fatal("menu Button.Content did not open menu")
	}
	must(t, h.Press("escape"))

	// Clearing Content via nil and typed nil restores default Icon + Text.
	var typedNil *TextElement
	for _, cleared := range []Element{nil, typedNil} {
		mode = fmt.Sprintf("%T", cleared)
		update(h, v, func() { content = cleared; withMenu = false; withIcon = true; text = "Save" })
		n := presentedNode(h, "root/action")
		if len(n.children) != 2 || n.children[0].builtInIcon() != IconSave || n.children[1].kind != kindText || n.children[1].text != "Save" {
			t.Fatalf("Content(%s) did not restore icon+text: children=%d", mode, len(n.children))
		}
	}
	noErrors(t, h)
}

func TestButtonContentRejectsInteractiveDescendants(t *testing.T) {
	var injected Element
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Button("btn", "Outer").Content(Div().Child(injected)),
		)
	})
	injected = Text("Safe")
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 120, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	before := presentedNode(h, "root/btn")

	for _, tc := range []struct {
		id string
		el Element
	}{
		{"nested", Button("nested", "Inner")},
		{"click", Div().ID("click").OnClick(func(*Cx) {})},
		{"dbl", Div().ID("dbl").OnDoubleClick(func(*Cx) {})},
		{"ctx", Div().ID("ctx").ContextMenu(func(*Cx) []MenuItem { return nil })},
		{"focus", Div().ID("focus").Focusable()},
		{"keys", Div().ID("keys").OnKeyDown(func(*Cx, KeyEvent) bool { return true })},
		{"wheel", Div().ID("wheel").OnWheel(func(*Cx, WheelEvent) bool { return true })},
		{"field", TextField("field", "")},
		{"memo-btn", Memo("memo", func(*Cx) Element { return Button("memo-btn", "Inner") })},
		{"row-click", ForEach(Slice([]string{"row"}, func(s string) string { return s }), func(*Cx, string) Element {
			return Div().ID("row-click").OnClick(func(*Cx) {})
		})},
	} {
		update(h, v, func() { injected = tc.el })
		errs := h.Errors()
		want := fmt.Sprintf(`contains "root/btn/%s", which takes input`, tc.id)
		if tc.id == "row-click" {
			want = `contains "root/btn/row/row-click", which takes input`
		}
		if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), want) || presentedNode(h, "root/btn") != before {
			t.Fatalf("case %s did not fail build and preserve old frame: errs=%v", tc.id, errs)
		}
	}

	// Indirect embedded View: safe on frame 1, dynamically inserts an interactive child on frame 2.
	embedInteractive := false
	childView := newView(func(*Cx) Element {
		if embedInteractive {
			return Button("embed-btn", "Inner")
		}
		return Text("Safe embedded")
	})
	embedRoot := newView(func(*Cx) Element {
		return Div().ID("root").Child(Button("btn", "Outer").Content(Embed(childView)))
	})
	hEmbed := NewHeadless(embedRoot, HeadlessOptions{Width: 300, Height: 120, verifyIncremental: true})
	defer hEmbed.Close()
	noErrors(t, hEmbed)
	beforeEmbed := presentedNode(hEmbed, "root/btn")
	update(hEmbed, childView, func() { embedInteractive = true })
	errs := hEmbed.Errors()
	if len(errs) == 0 || !strings.Contains(errs[len(errs)-1].Error(), `contains "root/btn/embed-btn", which takes input`) || presentedNode(hEmbed, "root/btn") != beforeEmbed {
		t.Fatalf("embedded View dynamic interactive child did not fail build and preserve old frame: errs=%v", errs)
	}
}

func TestButtonExtraColdBlockAlloc(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		if got := unsafe.Sizeof(ButtonElement{}); got != 632 {
			t.Fatalf("ButtonElement size = %d, want 632", got)
		}
	}

	plain := Button("plain", "OK").Tooltip("Confirm")
	if plain.extra != nil {
		t.Fatal("plain/tooltip button allocated extra")
	}
	plain.Content(nil)
	var typedNil *DivElement
	plain.Content(typedNil)
	if plain.extra != nil {
		t.Fatal("Content(nil) allocated extra")
	}

	var b *ButtonElement
	allocs := testing.AllocsPerRun(200, func() {
		b = Button("id", "Label").Tooltip("Tip")
	})
	if allocs > 1 {
		t.Fatalf("tooltip button allocs = %v, want <= 1 (button struct only)", allocs)
	}
	_ = b

	combined := Button("combo", "More").Content(Text("Custom")).Menu(MenuItem{ID: "a", Title: "A"})
	if combined.extra == nil || combined.contentElement() == nil || combined.menuSpec() == nil {
		t.Fatal("combined Menu + Content did not populate shared buttonExtra")
	}
}
