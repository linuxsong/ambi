package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestFormRoleLandmarkAndAccessibility(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Form("named").Label("Profile").Child(
				Field("Name", TextField("name", "Ada")),
			),
			Form("unnamed").Child(
				Field("Note", TextField("note", "hi")),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 320, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	named := h.Find("root/named")
	if named == nil || named.Role != string(RoleForm) || named.Label != "Profile" {
		t.Fatalf("named form semantic node = %+v, want role=form label=Profile", named)
	}
	unnamed := h.Find("root/unnamed")
	if unnamed == nil || unnamed.Role != string(RoleForm) || unnamed.Label != "" {
		t.Fatalf("unnamed form semantic node = %+v, want role=form empty label", unnamed)
	}

	axRoot := presentAX(t, h)
	axNamed := findAX(axRoot, "root/named")
	if axNamed == nil || axNamed.Role != string(RoleForm) || axNamed.Label != "Profile" {
		t.Fatalf("named form AX node = %+v", axNamed)
	}
	axUnnamed := findAX(axRoot, "root/unnamed")
	if axUnnamed == nil || axUnnamed.Role != string(RoleForm) || axUnnamed.Label != "" {
		t.Fatalf("unnamed form AX node = %+v", axUnnamed)
	}
}

func TestFormDisabledAndReadOnlyPropagation(t *testing.T) {
	readOnly := true
	disabled := false
	dlgOpen := true
	tfVal := "hello"
	taVal := "world"
	edVal := "code"
	sfVal := "find"
	cbVal := "opt"
	numVal := 10.0
	dateVal := DateOf(2026, time.December, 19)
	timeVal := TimeOf(9, 30, 0)
	rangeVal := DateRange{Start: DateOf(2026, time.December, 1), End: DateOf(2026, time.December, 5)}
	colorVal := RGB(0x336699)
	dlgVal := "confirm"

	subVal := "sub"
	childView := newView(func(cx *Cx) Element {
		return Div().ID("sub").Column().Gap(4).Child(
			TextField("sub-tf", subVal).OnChange(func(_ *Cx, s string) { subVal = s }),
		)
	})

	root := newView(func(cx *Cx) Element {
		f := Form("f").Label("Details").ReadOnly(readOnly).Disabled(disabled).Child(
			TextField("tf", tfVal).OnChange(func(_ *Cx, s string) { tfVal = s }),
			TextArea("ta", taVal).OnChange(func(_ *Cx, s string) { taVal = s }),
			Editor("ed", edVal).OnChange(func(_ *Cx, s string) { edVal = s }),
			SearchField("sf", sfVal).OnChange(func(_ *Cx, s string) { sfVal = s }),
			Combobox("cb", cbVal, []string{"opt", "opt2"}).OnChange(func(_ *Cx, s string) { cbVal = s }),
			NumberField("num", numVal).OnChange(func(_ *Cx, v float64) { numVal = v }),
			DateField("df", dateVal).OnChange(func(_ *Cx, d Date) { dateVal = d }),
			TimeField("tm", timeVal).OnChange(func(_ *Cx, tm TimeOfDay) { timeVal = tm }),
			DateRangeField("drf", rangeVal).OnChange(func(_ *Cx, r DateRange) { rangeVal = r }),
			ColorField("cf", colorVal).OnChange(func(_ *Cx, c Color) { colorVal = c }),
			ColorPicker("cp", colorVal).OnChange(func(_ *Cx, c Color) { colorVal = c }),
			Calendar("cal", dateVal).OnChange(func(_ *Cx, d Date) { dateVal = d }),
			RangeCalendar("rcal", rangeVal).OnChange(func(_ *Cx, r DateRange) { rangeVal = r }),
			Embed(childView),
		)
		if dlgOpen {
			f.Child(Dialog("dlg").Title("Confirm").Content(
				TextField("dlg-tf", dlgVal).OnChange(func(_ *Cx, s string) { dlgVal = s }),
			).Confirm("OK", nil))
		}
		return Div().ID("root").Column().Child(f)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 1200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Dialog inside a read-only Form stays editable.
	var dlgFound, dlgReadOnly bool
	h.do(func() {
		if dlgTF := h.w.presented.byID.get("root/f/dlg/body/dlg-tf"); dlgTF != nil && dlgTF.tf != nil {
			dlgFound = true
			dlgReadOnly = dlgTF.tf.readOnly
		}
	})
	if !dlgFound || dlgReadOnly {
		t.Fatalf("dialog text field inside read-only Form: found=%v readOnly=%v, want true/false", dlgFound, dlgReadOnly)
	}

	update(h, root, func() { dlgOpen = false })
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		for _, id := range []string{"root/f/tf", "root/f/ta", "root/f/ed", "root/f/sf", "root/f/cb", "root/f/num", "root/f/sub/sub-tf"} {
			n := f.byID.get(id)
			if n == nil || n.tf == nil || !n.tf.readOnly {
				t.Errorf("%s expected tf.readOnly=true", id)
			}
		}
		// NumberField hides its stepper while read-only.
		if f.byID.get("root/f/num-increment") != nil {
			t.Error("read-only form NumberField rendered increment stepper")
		}
		// DateField hides its calendar popup button while read-only.
		if f.byID.get("root/f/df/choose-date") != nil {
			t.Error("read-only form DateField rendered calendar button")
		}
		for _, id := range []string{"root/f/df", "root/f/tm", "root/f/drf", "root/f/cf"} {
			n := f.byID.get(id)
			if n == nil || n.attrs == nil || !n.attrs.semReadOnly {
				t.Errorf("%s expected semReadOnly=true", id)
			}
		}
	})

	// Typing into read-only TextField does not edit value.
	h.Focus("root/f/tf")
	h.Type("xyz")
	if tfVal != "hello" {
		t.Fatalf("read-only TextField mutated to %q", tfVal)
	}

	// Clearing Form.ReadOnly re-enables editing cleanly (including across childView).
	update(h, root, func() { readOnly = false })
	noErrors(t, h)
	h.Focus("root/f/sub/sub-tf")
	h.Type("!")
	if !strings.Contains(subVal, "!") {
		t.Fatalf("writable childView TextField did not accept input: %q", subVal)
	}

	// Form.Disabled disables all descendant inputs.
	update(h, root, func() { disabled = true })
	noErrors(t, h)
	h.do(func() {
		for _, id := range []string{"root/f/tf", "root/f/sub/sub-tf", "root/f/cf"} {
			if n := h.w.presented.byID.get(id); n == nil || !n.disabled {
				t.Errorf("%s expected disabled=true", id)
			}
		}
	})
}

func TestFormHorizontalLayoutAndNarrowFallback(t *testing.T) {
	layout := FormLayoutHorizontal
	labelW := float32(0) // default 120
	sidebarW := float32(0)

	childView := newView(func(cx *Cx) Element {
		return Field("Sub Email", TextField("sub-email", "a@b.com")).Error("Invalid")
	})

	root := newView(func(cx *Cx) Element {
		f := Form("f").Label("Account").Layout(layout).Child(
			Field("ID", TextField("id", "42")),
			Field("Full Name", TextField("name", "Ada")).Description("Public display name"),
			Field("", Checkbox("agree", true).Text("Agree to terms")),
			Embed(childView),
		)
		if labelW > 0 {
			f.LabelWidth(labelW)
		}
		host := Div().ID("side").Child(f)
		if sidebarW > 0 {
			host.Width(sidebarW)
		}
		return Div().ID("root").Column().Child(host)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkHorizontal := func(wantLabelW float32) {
		t.Helper()
		var failMsg string
		h.do(func() {
			f := h.w.presented
			idNode := f.byID.get("root/side/f/id")
			nameNode := f.byID.get("root/side/f/name")
			agreeNode := f.byID.get("root/side/f/agree")
			subNode := f.byID.get("root/side/f/sub-email")
			if idNode == nil || nameNode == nil || agreeNode == nil || subNode == nil {
				failMsg = "missing form controls"
				return
			}
			wantX := wantLabelW + 12
			for _, n := range []*node{idNode, nameNode, agreeNode, subNode} {
				if absDiff(n.bounds.X, wantX) > 1 {
					t.Errorf("%s X = %g, want aligned at %g (labelW=%g + gap=12)", n.id, n.bounds.X, wantX, wantLabelW)
				}
			}
			// Label sits to the left of the control (same top Y, X=0).
			fieldDiv := f.parent(f.parent(nameNode))
			labelDiv := fieldDiv.children[0]
			if labelDiv.bounds.X != 0 || labelDiv.bounds.Width != wantLabelW {
				t.Errorf("label slot bounds = %+v, want X=0 W=%g", labelDiv.bounds, wantLabelW)
			}
			if absDiff(labelDiv.bounds.Y, nameNode.bounds.Y) > 1 {
				t.Errorf("label Y=%g vs control Y=%g not side-by-side", labelDiv.bounds.Y, nameNode.bounds.Y)
			}
		})
		if failMsg != "" {
			t.Fatal(failMsg)
		}
	}

	checkVertical := func() {
		t.Helper()
		var failMsg string
		h.do(func() {
			f := h.w.presented
			nameNode := f.byID.get("root/side/f/name")
			if nameNode == nil {
				failMsg = "missing name node"
				return
			}
			if nameNode.bounds.X != 0 {
				t.Errorf("vertical fallback control X = %g, want 0", nameNode.bounds.X)
			}
			fieldDiv := f.parent(nameNode)
			labelDiv := fieldDiv.children[0]
			if nameNode.bounds.Y <= labelDiv.bounds.Y {
				t.Errorf("vertical fallback control Y=%g not below label Y=%g", nameNode.bounds.Y, labelDiv.bounds.Y)
			}
		})
		if failMsg != "" {
			t.Fatal(failMsg)
		}
	}

	// Default horizontal LabelWidth=120.
	checkHorizontal(120)

	// Clicking label in horizontal layout still focuses its control.
	h.do(func() {
		fieldDiv := h.w.presented.parent(h.w.presented.parent(h.w.presented.byID.get("root/side/f/name")))
		lbl := fieldDiv.children[0]
		p := lbl.bounds.Center()
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
	})
	if got := h.Focused(); got != "root/side/f/name" {
		t.Fatalf("click horizontal label focused %q, want root/side/f/name", got)
	}

	// Custom LabelWidth=160 aligns all fields including child View.
	update(h, root, func() { labelW = 160 })
	noErrors(t, h)
	checkHorizontal(160)

	// Narrow parent sidebar (< 420 px) falls back to vertical within the same frame.
	update(h, root, func() { sidebarW = 320 })
	noErrors(t, h)
	checkVertical()

	// Widening parent restores horizontal.
	update(h, root, func() { sidebarW = 500 })
	noErrors(t, h)
	checkHorizontal(160)

	// Window resize below breakpoint falls back to vertical and recovers on widen.
	update(h, root, func() { sidebarW = 0 })
	noErrors(t, h)
	checkHorizontal(160)
	h.Resize(360, 480, 1)
	noErrors(t, h)
	checkVertical()
	h.Resize(600, 480, 1)
	noErrors(t, h)
	checkHorizontal(160)

	// Explicit Vertical always stacks vertically even in wide window.
	update(h, root, func() { layout = FormLayoutVertical })
	noErrors(t, h)
	checkVertical()
}

func TestFormHorizontalInWideRowDoesNotFalseCollapse(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Row().Child(
			Form("f").Layout(FormLayoutHorizontal).Child(
				Field("Name", TextField("name", "Ada")),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	n := presentedNode(h, "root/f/name")
	if n == nil || absDiff(n.bounds.X, 132) > 1 {
		t.Fatalf("horizontal form in wide Row collapsed unexpectedly: bounds=%+v", n)
	}

	// Explicit narrow Width on Form collapses on the first pass without relayout.
	vNarrow := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Form("f").Layout(FormLayoutHorizontal).Width(360).Child(
				Field("Name", TextField("name", "Ada")),
			),
		)
	})
	h2 := NewHeadless(vNarrow, HeadlessOptions{Width: 800, Height: 300, verifyIncremental: true})
	defer h2.Close()
	noErrors(t, h2)
	if n2 := presentedNode(h2, "root/f/name"); n2 == nil || n2.bounds.X != 0 {
		t.Fatalf("explicit Width(360) Form did not fall back to vertical: %+v", n2)
	}
}

func TestFormImplicitEnterSubmit(t *testing.T) {
	submitAct := NewAction("test.form.submit", Mutate)
	formSubmits := 0
	actionSubmits := 0
	fieldSubmits := 0
	searchSubmits := 0
	buttonClicks := 0
	dialogConfirms := 0
	dlgOpen := false

	root := newView(func(cx *Cx) Element {
		box := Div().ID("root").Column().Gap(8).
			On(submitAct.Handle(func(*Cx) error { actionSubmits++; return nil })).
			Child(
				Form("f").Label("Login").
					OnSubmit(func(*Cx) { formSubmits++ }).
					SubmitAction(submitAct).
					Child(
						TextField("plain", "alice"),
						TextField("own", "bob").OnSubmit(func(*Cx) { fieldSubmits++ }),
						NumberField("age", 30),
						SearchField("search", "q").OnSubmit(func(*Cx) { searchSubmits++ }),
						Combobox("combo", "a", []string{"alpha", "beta"}),
						TextArea("bio", "line1"),
						Editor("ed", "code"),
						Button("btn", "Click").OnClick(func(*Cx) { buttonClicks++ }),
					),
				Form("disabled-form").Disabled(true).OnSubmit(func(*Cx) { formSubmits++ }).Child(
					TextField("dtf", "x"),
				),
			)
		if dlgOpen {
			box.Child(Dialog("dlg").Title("Edit").
				Content(Form("dlg-form").OnSubmit(func(*Cx) { formSubmits++ }).Child(
					TextField("dlg-input", "val"),
					Combobox("dlg-combo", "a", []string{"alpha"}),
				)).
				Confirm("OK", func(*Cx) { dialogConfirms++ }))
		}
		return box
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 700, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1. Plain single-line TextField Enter triggers Form OnSubmit and SubmitAction.
	h.Focus("root/f/plain")
	h.Press("enter")
	if formSubmits != 1 || actionSubmits != 1 {
		t.Fatalf("plain TextField Enter: form=%d action=%d, want 1/1", formSubmits, actionSubmits)
	}

	// 2. Modified Enter (e.g. Shift+Enter) does not trigger implicit submit.
	h.Press("shift-enter")
	if formSubmits != 1 {
		t.Fatalf("Shift+Enter triggered submit: %d", formSubmits)
	}

	// 3. NumberField commits and bubbles Enter to Form.
	h.Focus("root/f/age")
	h.Press("enter")
	if formSubmits != 2 || actionSubmits != 2 {
		t.Fatalf("NumberField Enter: form=%d action=%d, want 2/2", formSubmits, actionSubmits)
	}

	// 4. TextField with its own OnSubmit handles Enter without double-submitting Form.
	h.Focus("root/f/own")
	h.Press("enter")
	if fieldSubmits != 1 || formSubmits != 2 {
		t.Fatalf("own OnSubmit field: field=%d form=%d, want 1/2", fieldSubmits, formSubmits)
	}

	// 5. SearchField does not implicitly submit enclosing Form.
	h.Focus("root/f/search")
	h.Press("enter")
	if searchSubmits != 1 || formSubmits != 2 {
		t.Fatalf("SearchField Enter: search=%d form=%d, want 1/2", searchSubmits, formSubmits)
	}

	// 6. TextArea and Editor consume Enter and do not submit Form.
	h.Focus("root/f/bio")
	h.Press("enter")
	h.Focus("root/f/ed")
	h.Press("enter")
	if formSubmits != 2 {
		t.Fatalf("multiline controls triggered Form submit: %d", formSubmits)
	}

	// 7. Button Enter activates the button, not Form.
	h.Focus("root/f/btn")
	h.Press("enter")
	if buttonClicks != 1 || formSubmits != 2 {
		t.Fatalf("Button Enter: clicks=%d form=%d, want 1/2", buttonClicks, formSubmits)
	}

	// 8. IME composing blocks Enter from submitting Form.
	h.Focus("root/f/plain")
	h.do(func() {
		(*platformHandler)(h.w).Preedit("ni", 2)
	})
	h.Press("enter")
	if formSubmits != 2 {
		t.Fatalf("IME composing Enter triggered Form submit: %d", formSubmits)
	}
	h.do(func() {
		(*platformHandler)(h.w).Preedit("", 0)
	})

	// 9. Open Combobox popup suppresses Form implicit submit.
	h.Focus("root/f/combo")
	h.Type("a")
	noErrors(t, h)
	h.Press("enter")
	if formSubmits != 2 {
		t.Fatalf("open Combobox popup Enter triggered Form submit: %d", formSubmits)
	}

	// 10. Form inside a Dialog submits the Form (not Dialog.Confirm), unless a popup sits above the Dialog.
	update(h, root, func() { dlgOpen = true })
	noErrors(t, h)
	h.Focus("root/dlg/body/dlg-form/dlg-input")
	h.Press("enter")
	if formSubmits != 3 || dialogConfirms != 0 {
		t.Fatalf("Dialog inner Form Enter: form=%d dlgConfirm=%d, want 3/0", formSubmits, dialogConfirms)
	}
	h.Focus("root/dlg/body/dlg-form/dlg-combo")
	h.Type("a")
	noErrors(t, h)
	h.Press("enter")
	if formSubmits != 3 {
		t.Fatalf("popup above Dialog Form triggered submit: %d", formSubmits)
	}
}

func TestFormFocusFirstInvalid(t *testing.T) {
	errA := ""
	errB := "Required"
	errDate := "Bad date"
	errRadio := "Pick one"
	disableB := false
	hideB := false
	var lastResult bool

	root := newView(func(cx *Cx) Element {
		fieldB := Field("B", TextField("b", "").Disabled(disableB)).Error(errB)
		if hideB {
			fieldB.Hidden(true)
		}
		return Div().ID("root").Column().Gap(6).Child(
			Form("f").Label("Check").Child(
				Field("A", TextField("a", "ok")).Error(errA),
				fieldB,
				Field("Date", DateField("d", DateOf(2026, time.December, 19))).Error(errDate),
				Field("Plan", RadioGroup("plan", 0).Child(
					Radio("p0", 0).Text("Free"),
					Radio("p1", 1).Text("Pro"),
				)).Error(errRadio),
			),
			Button("go", "Validate").OnClick(func(cx *Cx) {
				lastResult = cx.FocusFirstInvalid(cx.ID("root/f"))
			}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// First invalid is B.
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if !lastResult || h.Focused() != "root/f/b" {
		t.Fatalf("FocusFirstInvalid = %v focus=%q, want true root/f/b", lastResult, h.Focused())
	}

	// Disabled B is skipped -> composite DateField focuses its first focusable segment.
	update(h, root, func() { disableB = true })
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if !lastResult || !strings.HasPrefix(h.Focused(), "root/f/d/") {
		t.Fatalf("FocusFirstInvalid with composite DateField = %v focus=%q, want true root/f/d/*", lastResult, h.Focused())
	}

	// Hidden B and valid DateField -> composite RadioGroup focuses its selected radio.
	update(h, root, func() { disableB = false; hideB = true; errDate = "" })
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if !lastResult || h.Focused() != "root/f/plan/p0" {
		t.Fatalf("FocusFirstInvalid with RadioGroup = %v focus=%q, want true root/f/plan/p0", lastResult, h.Focused())
	}

	// All valid -> returns false and leaves focus unchanged.
	update(h, root, func() { errB = ""; errRadio = "" })
	h.Focus("root/f/a")
	if err := h.Click("root/go"); err != nil {
		t.Fatal(err)
	}
	if lastResult || h.Focused() != "root/go" {
		t.Fatalf("all-valid FocusFirstInvalid = %v focus=%q, want false root/go", lastResult, h.Focused())
	}
}

func TestGroupBoxVariantsSemanticsAndSlots(t *testing.T) {
	trailingClicks := 0
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(12).Child(
			GroupBox("General").
				Description("Core settings").
				HeaderTrailing(Button("reset", "Reset").OnClick(func(*Cx) { trailingClicks++ })).
				Footer("Changes apply immediately.").
				ControlSize(ControlSizeCompact).
				Child(TextField("site", "ambi")),
			GroupBox("Appearance").
				Variant(GroupBoxFilled).
				Child(Text("Filled surface").ID("filled-txt")),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if err := h.Click("root/reset"); err != nil {
		t.Fatal(err)
	}
	if trailingClicks != 1 {
		t.Fatalf("HeaderTrailing button clicks = %d, want 1", trailingClicks)
	}

	// ControlSize on GroupBox propagates to HeaderTrailing and body children.
	if btn := presentedNode(h, "root/reset"); btn == nil || btn.bounds.Height != 24 {
		t.Fatalf("GroupBox Compact trailing button height = %+v, want 24", btn)
	}
	if tf := presentedNode(h, "root/site"); tf == nil || tf.bounds.Height != 24 {
		t.Fatalf("GroupBox Compact child field height = %+v, want 24", tf)
	}

	h.do(func() {
		rootNode := h.w.presented.byID.get("root")
		outline := rootNode.children[0]
		filled := rootNode.children[1]
		if outline.role != RoleGroup || outline.label != "General" {
			t.Errorf("outline GroupBox role=%q label=%q", outline.role, outline.label)
		}
		if outline.attrs == nil || outline.attrs.description != "Core settings" {
			t.Errorf("outline GroupBox description = %+v", outline.attrs)
		}
		outlineBody := outline.children[1]
		if outlineBody.style.set[0]&(sBg|sDefaultBg) != 0 || outlineBody.style.borderW[0] != 1 {
			t.Errorf("GroupBoxOutline body bgBits=%#x border=%v, want no bg and 1px border", outlineBody.style.set[0]&(sBg|sDefaultBg), outlineBody.style.borderW)
		}
		filledBody := filled.children[1]
		if filledBody.style.set[0]&sDefaultBg == 0 || filledBody.style.bg != h.w.app.theme.Surface {
			t.Errorf("GroupBoxFilled body missing Surface defaultBg: set=%#x bg=%+v", filledBody.style.set[0], filledBody.style.bg)
		}
	})

	// AccessKit exposes labeled GroupBox as roleGroup.
	axRoot := presentAX(t, h)
	var groupLabels []string
	var walk func(*platform.AXNode)
	walk = func(n *platform.AXNode) {
		if n == nil {
			return
		}
		if n.Role == string(RoleGroup) && n.Label != "" {
			groupLabels = append(groupLabels, n.Label)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(axRoot)
	if len(groupLabels) < 2 || groupLabels[0] != "General" || groupLabels[1] != "Appearance" {
		t.Fatalf("AX group labels = %v, want [General Appearance]", groupLabels)
	}
}

func TestCardSurfaceElevationInteractiveAndClick(t *testing.T) {
	clicks := 0
	dark := false
	elevated := true

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Card().ID("flat").Child(Text("Flat Card")),
			Card().ID("elev").Elevated(elevated).Child(Text("Elevated Card")),
			Card().ID("elev-cleared").Elevated(true).Elevation(ElevationNone).Child(Text("Cleared")),
			Card().ID("elev-custom-bg").Elevated(true).Background(RGB(0x112233)).Child(Text("CustomBg")),
			Card().ID("click-card").OnClick(func(*Cx) { clicks++ }).Child(Text("Open Item")),
			Card().ID("hover-card").Interactive(true).HoverStyle(func(s *Style) { s.BorderColor(RGB(0xff0000)) }).Child(Text("Inspect")),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 520, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkSurfaces := func() {
		t.Helper()
		h.do(func() {
			f := h.w.presented
			th := h.w.app.theme
			flat := f.byID.get("root/flat")
			if flat.style.set[0]&sBg != 0 || flat.style.set[0]&sDefaultBg == 0 {
				t.Errorf("flat Card should use defaultBg without sBg: set0=%#x", flat.style.set[0])
			}
			flatRes := resolveElevation(&flat.style, th, false)
			if !flatRes.bgSet || flatRes.bg != th.Surface || flatRes.shadowSet {
				t.Errorf("flat Card resolved = %+v, want opaque Surface without shadow", flatRes)
			}

			elev := f.byID.get("root/elev")
			elevRes := resolveElevation(&elev.style, th, false)
			if elevated {
				if elev.style.elevationValue() != ElevationRaised || !elevRes.shadowSet {
					t.Errorf("elevated Card should use ElevationRaised with shadow: elev=%v res=%+v", elev.style.elevationValue(), elevRes)
				}
				if dark && elevRes.bg == th.Surface {
					t.Errorf("dark elevated Card did not apply tonal surface lift: %+v", elevRes.bg)
				}
			} else if elev.style.elevationValue() != ElevationNone || !elevRes.bgSet || elevRes.bg != th.Surface || elevRes.shadowSet {
				t.Errorf("Elevated(false) Card should fall back to opaque Surface without shadow: %+v", elevRes)
			}

			cleared := f.byID.get("root/elev-cleared")
			clearedRes := resolveElevation(&cleared.style, th, false)
			if cleared.style.elevationValue() != ElevationNone || !clearedRes.bgSet || clearedRes.bg != th.Surface || clearedRes.shadowSet {
				t.Errorf("Elevation(ElevationNone) Card should fall back to opaque Surface: %+v", clearedRes)
			}

			custom := f.byID.get("root/elev-custom-bg")
			customRes := resolveElevation(&custom.style, th, false)
			if customRes.bg != RGB(0x112233) || !customRes.shadowSet {
				t.Errorf("explicit Background Card lost bg or shadow: %+v", customRes)
			}
		})
	}

	checkSurfaces()

	// Switch to DarkTheme and confirm dark tonal lift on elevated Card.
	dark = true
	h.Run(func(a *App) { a.SetTheme(DarkTheme()) })
	noErrors(t, h)
	checkSurfaces()

	// Toggle Elevated(false) -> falls back to opaque flat Surface.
	update(h, root, func() { elevated = false })
	noErrors(t, h)
	checkSurfaces()

	// Clickable card semantics, mouse activation, and keyboard activation.
	sem := h.Find("root/click-card")
	if sem == nil || sem.Role != string(RoleButton) || sem.Label != "Open Item" {
		t.Fatalf("clickable Card semantic node = %+v, want role=button label='Open Item'", sem)
	}
	if err := h.Click("root/click-card"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("Card click count = %d, want 1", clicks)
	}
	h.Focus("root/click-card")
	h.Press("enter")
	h.Press("space")
	if clicks != 3 {
		t.Fatalf("Card keyboard activation count = %d, want 3", clicks)
	}

	// Default interactive Card hover highlights border with Theme.Accent without setting sBg.
	if err := h.Hover("root/click-card"); err != nil {
		t.Fatal(err)
	}
	h.Advance(250 * time.Millisecond)
	noErrors(t, h)
	var clickBorder, wantAccent Color
	var clickSet0 uint64
	h.do(func() {
		f := h.w.presented
		cc := f.byID.get("root/click-card")
		s := cc.style
		if ov, ok := f.paintOverrides[cc]; ok {
			s = ov
		}
		clickBorder, clickSet0, wantAccent = s.borderC, s.set[0], h.w.app.theme.Accent
	})
	if clickBorder != wantAccent || clickSet0&sBg != 0 {
		t.Fatalf("hovered default interactive Card borderC=%+v want=%+v set0=%#x", clickBorder, wantAccent, clickSet0)
	}

	// Interactive card hover border highlight & caller HoverStyle precedence without setting sBg.
	if err := h.Hover("root/hover-card"); err != nil {
		t.Fatal(err)
	}
	h.Advance(250 * time.Millisecond)
	noErrors(t, h)
	var hoverBorder Color
	var hoverSet0 uint64
	h.do(func() {
		f := h.w.presented
		hc := f.byID.get("root/hover-card")
		s := hc.style
		if ov, ok := f.paintOverrides[hc]; ok {
			s = ov
		}
		hoverBorder = s.borderC
		hoverSet0 = s.set[0]
	})
	if hoverBorder != RGB(0xff0000) || hoverSet0&sBg != 0 {
		t.Fatalf("hovered interactive Card borderC=%+v set0=%#x", hoverBorder, hoverSet0)
	}

	// Clickable Card without ID reports a build error.
	bad := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Card().OnClick(func(*Cx) {}))
	})
	hBad := NewHeadless(bad, HeadlessOptions{Width: 300, Height: 200})
	defer hBad.Close()
	if errs := hBad.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
		t.Fatalf("OnClick Card without ID errors = %v, want ID error", errs)
	}

	// Interactive(true) Card without ID also reports a build error.
	badInt := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(Card().Interactive(true))
	})
	hBadInt := NewHeadless(badInt, HeadlessOptions{Width: 300, Height: 200})
	defer hBadInt.Close()
	if errs := hBadInt.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "needs an ID") {
		t.Fatalf("Interactive Card without ID errors = %v, want ID error", errs)
	}

	// Active press feedback on interactive Card switches border to AccentActive.
	var clickCenter Point
	var wantActive Color
	h.do(func() {
		cc := h.w.presented.byID.get("root/click-card")
		clickCenter = cc.bounds.Center()
		wantActive = h.w.app.theme.AccentActive
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: clickCenter.X, Y: clickCenter.Y})
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: clickCenter.X, Y: clickCenter.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
	})
	h.Advance(250 * time.Millisecond)
	noErrors(t, h)
	var activeBorder Color
	h.do(func() {
		f := h.w.presented
		cc := f.byID.get("root/click-card")
		s := cc.style
		if ov, ok := f.paintOverrides[cc]; ok {
			s = ov
		}
		activeBorder = s.borderC
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: clickCenter.X, Y: clickCenter.Y, Button: platform.PointerButtonPrimary, Clicks: 1})
	})
	if activeBorder != wantActive {
		t.Fatalf("pressed interactive Card borderC=%+v, want AccentActive=%+v", activeBorder, wantActive)
	}
}

func TestFormReadOnlyAllInputControlsSemanticsAndAX(t *testing.T) {
	readOnly := false
	selKey := "One"
	chkVal := true
	swVal := false
	radVal := 0
	segVal := "a"
	segMulti := []string{"x"}
	sldVal := float32(40)
	rsStart, rsEnd := float32(20), float32(80)

	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(6).Child(
			Form("f").Label("Prefs").ReadOnly(readOnly).Child(
				SelectStrings("sel", []string{"One", "Two"}).SelectedKey(selKey).OnSelect(func(_ *Cx, k, _ string) { selKey = k }),
				Checkbox("chk", chkVal).Text("Accept").OnToggle(func(_ *Cx, v bool) { chkVal = v }),
				Checkbox("sw", swVal).Switch().Text("Notify").OnToggle(func(_ *Cx, v bool) { swVal = v }),
				RadioGroup("rg", radVal).Label("Tier").OnSelect(func(_ *Cx, v int) { radVal = v }).Child(
					Radio("r0", 0).Text("Free"),
					Radio("r1", 1).Text("Pro"),
				),
				Segmented("seg", segVal).Option("a", "A").Option("b", "B").
					OnSelect(func(_ *Cx, k string) { segVal = k }),
				Segmented("segm", "").SelectedKeys(segMulti).
					Option("x", "X").Option("y", "Y").
					OnToggle(func(_ *Cx, k string, on bool) {
						if on {
							segMulti = append(segMulti, k)
						}
					}),
				Slider("sld", sldVal, 0, 100).Width(160).OnChange(func(_ *Cx, v float32) { sldVal = v }),
				RangeSlider("rs", rsStart, rsEnd, 0, 100).Width(160).OnChange(func(_ *Cx, a, b float32) { rsStart, rsEnd = a, b }),
			),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Open Select dropdown first, then switch Form to ReadOnly(true): open dropdown closes.
	must(t, h.Click("root/f/sel"))
	noErrors(t, h)
	if presentedNode(h, "root/f/sel/options/o0") == nil {
		t.Fatal("Select dropdown did not open before ReadOnly")
	}

	update(h, root, func() { readOnly = true })
	noErrors(t, h)

	if presentedNode(h, "root/f/sel/options/o0") != nil {
		t.Fatal("ReadOnly Select kept option popup open")
	}

	// Visual & structural checks: CursorDefault, no chevron on Select, not disabled.
	h.do(func() {
		f := h.w.presented
		sel := f.byID.get("root/f/sel")
		if sel.disabled || sel.style.cursor != CursorDefault || len(sel.children) != 1 || sel.value != "One" {
			t.Errorf("ReadOnly Select: disabled=%v cursor=%v children=%d value=%q", sel.disabled, sel.style.cursor, len(sel.children), sel.value)
		}
		for _, id := range []string{"root/f/chk", "root/f/sw", "root/f/rg/r0", "root/f/seg/b", "root/f/segm/y", "root/f/sld", "root/f/rs"} {
			n := f.byID.get(id)
			if n == nil || n.disabled || n.style.cursor != CursorDefault {
				t.Errorf("%s expected enabled read-only with CursorDefault: %+v", id, n)
			}
		}
	})

	// Interactions must not mutate any of the 7 controls while Radio arrows still inspect focus.
	must(t, h.Click("root/f/sel"))
	h.Focus("root/f/sel")
	h.Press("down")
	must(t, h.Click("root/f/chk"))
	must(t, h.Click("root/f/sw"))
	must(t, h.Click("root/f/rg/r1"))
	h.Focus("root/f/rg/r0")
	h.Press("down")
	if h.Focused() != "root/f/rg/r1" {
		t.Fatalf("ReadOnly Radio arrow navigation focused %q, want root/f/rg/r1", h.Focused())
	}
	must(t, h.Click("root/f/seg/b"))
	must(t, h.Click("root/f/segm/y"))
	must(t, h.Click("root/f/sld"))
	h.Focus("root/f/sld")
	h.Press("right")
	h.Focus("root/f/rs/start")
	h.Press("right")
	// AX increment/decrement on read-only Slider & RangeSlider must not panic or mutate.
	h.do(func() {
		(*platformHandler)(h.w).AXAction("root/f/sld", "increment")
		(*platformHandler)(h.w).AXAction("root/f/sld", "decrement")
		(*platformHandler)(h.w).AXAction("root/f/rs/start", "increment")
		(*platformHandler)(h.w).AXAction("root/f/rs/end", "decrement")
	})
	if selKey != "One" || !chkVal || swVal || radVal != 0 || segVal != "a" || len(segMulti) != 1 || sldVal != 40 || rsStart != 20 || rsEnd != 80 {
		t.Fatalf("ReadOnly Form mutated state: sel=%q chk=%v sw=%v rad=%d seg=%q segm=%v sld=%g rs=[%g,%g]",
			selKey, chkVal, swVal, radVal, segVal, segMulti, sldVal, rsStart, rsEnd)
	}

	// Semantics & AccessKit AXNode checks: ReadOnly=true, no set_value / Options on Select, slider keeps Min/Max.
	selSem := h.Find("root/f/sel")
	if selSem == nil || !selSem.ReadOnly || selSem.Value != "One" || len(selSem.Options) != 0 || slices.Contains(selSem.Actions, agent.OpSetValue) {
		t.Fatalf("ReadOnly Select semantics = %+v", selSem)
	}
	sldSem := h.Find("root/f/sld")
	if sldSem == nil || !sldSem.ReadOnly || sldSem.Min == nil || sldSem.Max == nil || slices.Contains(sldSem.Actions, agent.OpSetValue) {
		t.Fatalf("ReadOnly Slider semantics = %+v", sldSem)
	}
	axRoot := presentAX(t, h)
	for _, id := range []string{
		"root/f/sel", "root/f/chk", "root/f/sw", "root/f/rg", "root/f/rg/r0",
		"root/f/seg", "root/f/seg/a", "root/f/segm", "root/f/segm/x",
		"root/f/sld", "root/f/rs/start", "root/f/rs/end",
	} {
		ax := findAX(axRoot, id)
		if ax == nil || !ax.ReadOnly {
			t.Errorf("AXNode %s expected ReadOnly=true: %+v", id, ax)
		}
	}
}

func TestFormLayerLayoutAndCrossLayerSubmitBoundaries(t *testing.T) {
	// 1a. FormLayoutHorizontal with ID inside Dialog (400px card - 40px padding = 360px < 420px) collapses to vertical.
	vDlgLayout := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Dialog("dlg").Title("Edit").
				Content(Form("df").Layout(FormLayoutHorizontal).Child(
					Field("Title", TextField("title", "hello")),
				)).
				Confirm("OK", nil),
		)
	})
	hDlgLayout := NewHeadless(vDlgLayout, HeadlessOptions{Width: 800, Height: 600, verifyIncremental: true})
	defer hDlgLayout.Close()
	noErrors(t, hDlgLayout)
	hDlgLayout.do(func() {
		f := hDlgLayout.w.presented
		tf := f.byID.get("root/dlg/body/df/title")
		fieldDiv := f.parent(tf)
		if tf == nil || fieldDiv == nil || tf.bounds.Y <= fieldDiv.children[0].bounds.Y {
			t.Errorf("Dialog narrow Horizontal Form did not collapse to vertical: tf=%+v", tf)
		}
	})

	// 1b. Unnamed Form("") inside Dialog submits on Enter instead of confirming Dialog.
	dlgFormSubmits := 0
	dlgConfirms := 0
	vDlg := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Dialog("dlg").Title("Edit").
				Content(Form("").OnSubmit(func(*Cx) { dlgFormSubmits++ }).Child(
					Field("Title", TextField("title", "hello")),
				)).
				Confirm("OK", func(*Cx) { dlgConfirms++ }),
		)
	})
	hDlg := NewHeadless(vDlg, HeadlessOptions{Width: 800, Height: 600, verifyIncremental: true})
	defer hDlg.Close()
	noErrors(t, hDlg)
	hDlg.Focus("root/dlg/body/title")
	hDlg.Press("enter")
	if dlgFormSubmits != 1 || dlgConfirms != 0 {
		t.Fatalf("unnamed Form inside Dialog Enter: form=%d dlg=%d, want 1/0", dlgFormSubmits, dlgConfirms)
	}

	// 2. FormLayoutHorizontal inside narrow Sheet collapses to vertical.
	vSheet := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Sheet("sh").Open(true).Title("Panel").Size(340).Child(
				Form("sf").Layout(FormLayoutHorizontal).Child(
					Field("Name", TextField("name", "ada")),
				),
			),
		)
	})
	hSheet := NewHeadless(vSheet, HeadlessOptions{Width: 900, Height: 600, verifyIncremental: true})
	defer hSheet.Close()
	noErrors(t, hSheet)
	hSheet.do(func() {
		f := hSheet.w.presented
		tf := f.byID.get("root/sh/body/sf/name")
		fieldDiv := f.parent(tf)
		if tf == nil || fieldDiv == nil || tf.bounds.Y <= fieldDiv.children[0].bounds.Y {
			t.Errorf("narrow Sheet Horizontal Form did not collapse to vertical: tf=%+v", tf)
		}
	})

	// 3. FormLayoutHorizontal inside Popover().MaxWidth(600) stays horizontal (does not false-collapse).
	vPop := newView(func(cx *Cx) Element {
		return Div().ID("root").Child(
			Popover("pop").MaxWidth(600).Content(
				Form("pf").Layout(FormLayoutHorizontal).Child(
					Field("Email", TextField("email", "a@b.com")),
				),
			),
		)
	})
	hPop := NewHeadless(vPop, HeadlessOptions{Width: 900, Height: 600, verifyIncremental: true})
	defer hPop.Close()
	noErrors(t, hPop)
	hPop.do(func() {
		f := hPop.w.presented
		tf := f.byID.get("root/pop/pf/email")
		if tf == nil || tf.bounds.X < 120 {
			t.Errorf("Popover.MaxWidth(600) Horizontal Form false-collapsed: tf=%+v", tf)
		}
	})

	// 4. Non-modal Popover input Enter must NOT bubble to enclosing named or unnamed Form;
	// SearchField without OnSubmit must NOT submit Form; typed-nil children must NOT panic.
	namedSubmits := 0
	unnamedSubmits := 0
	var typedNil *DivElement
	vCross := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Form("named").OnSubmit(func(*Cx) { namedSubmits++ }).Child(
				typedNil,
				SearchField("bare-search", "q"),
				Popover("npop").Content(TextField("npop-in", "x")),
			),
			Form("").OnSubmit(func(*Cx) { unnamedSubmits++ }).Child(
				typedNil,
				Popover("upop").Content(TextField("upop-in", "y")),
			),
			GroupBox("SafeGB").Child(typedNil, Text("ok")),
			Card().ID("safe-card").Child(typedNil, Text("ok")),
		)
	})
	hCross := NewHeadless(vCross, HeadlessOptions{Width: 640, Height: 480, verifyIncremental: true})
	defer hCross.Close()
	noErrors(t, hCross)

	hCross.Focus("root/named/bare-search")
	hCross.Press("enter")
	hCross.Focus("root/named/npop/npop-in")
	hCross.Press("enter")
	hCross.Focus("root/upop/upop-in")
	hCross.Press("enter")
	if namedSubmits != 0 || unnamedSubmits != 0 {
		t.Fatalf("cross-layer Popover or bare SearchField submitted Form: named=%d unnamed=%d", namedSubmits, unnamedSubmits)
	}
}
