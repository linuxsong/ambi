package ui

import (
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestDirectionalInputFallbackAndCaret(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	value, placeholder := "", "12 (34)"
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(12).Child(
			TextField("field", value).OnChange(func(_ *Cx, s string) { value = s }).Placeholder(placeholder).Width(170),
			TextArea("area", value).OnChange(func(_ *Cx, s string) { value = s }).Placeholder(placeholder).Width(170).Height(52),
			Editor("editor", value).OnChange(func(_ *Cx, s string) { value = s }).Placeholder(placeholder).Width(170).Height(52),
			SearchField("search", value).OnChange(func(_ *Cx, s string) { value = s }).Placeholder(placeholder).Width(170),
			Combobox("combo", value, []string{"first", "second"}).OnChange(func(_ *Cx, s string) { value = s }).Placeholder(placeholder).Width(170),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 350, Height: 300, verifyIncremental: true})
	defer h.Close()
	for _, dir := range []LayoutDirection{ltr, rtl} {
		setTestWindowDirection(h, dir)
		for _, c := range []struct {
			value, placeholder string
			strong             LayoutDirection
		}{
			{"", "", LayoutDirectionAutomatic},
			{"", "12 (34)", LayoutDirectionAutomatic},
			{"", "Latin", ltr},
			{"", "שלום", rtl},
			{"123", "", LayoutDirectionAutomatic},
			{"אבג", "", rtl},
			{"abc", "", ltr},
		} {
			wantDir := c.strong.resolve(dir)
			update(h, root, func() { value, placeholder = c.value, c.placeholder })
			for _, id := range []string{"root/field", "root/area", "root/editor", "root/search", "root/combo"} {
				h.Focus(id)
				h.do(func() {
					w := h.w
					n := w.presented.byID.get(id)
					ed := w.fieldEdit(n)
					ed.move(0, false)
					w.markDirty()
				})
				h.do(func() {
					w := h.w
					n := w.presented.byID.get(id)
					box := n.contentBox()
					if !n.tf.multiline {
						box = n.fieldBox()
					}
					want := startEdge(box, wantDir)
					x, y, width, height, ok := w.imeRect(0, 0)
					if !ok || width != 0 || height <= 0 || !within(x, want, 1) ||
						!within(x, n.caret.X, 1) || !within(y, n.caret.Y, 1) {
						t.Errorf("%s in %v with %q / %q: IME (%g,%g %gx%g) ok=%v, caret %v; want x=%g",
							id, dir, c.value, c.placeholder, x, y, width, height, ok, n.caret, want)
					}
					if isEditor(n) {
						b := builder{w: w, f: w.presented, th: w.app.theme, fonts: w.app.fonts, scale: w.scale}
						caret := b.editorCaretRect(n)
						if !within(caret.X, x, 1) || !within(caret.Y, y, 1) || !within(caret.Height, height, 1) {
							t.Errorf("%s in %v with %q / %q: editor caret %v, IME (%g,%g) h=%g",
								id, dir, c.value, c.placeholder, caret, x, y, height)
						}
					}
				})
			}
		}
	}
	noErrors(t, h)
}

func TestDirectionalEditVisualMovementAndReveal(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	mixed := "abc אבג def"
	value := mixed
	root := newView(func(*Cx) Element {
		return Div().Column().Child(
			TextField("wide", value).OnChange(func(_ *Cx, s string) { value = s }).Width(200),
			TextField("narrow", value).OnChange(func(_ *Cx, s string) { value = s }).Width(76),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 130, verifyIncremental: true})
	defer h.Close()
	for _, dir := range []LayoutDirection{ltr, rtl} {
		setTestWindowDirection(h, dir)
		update(h, root, func() { value = mixed })
		h.Focus("wide")
		must(t, h.Press("home"))
		walkCaret(t, h, "wide", "right", []int{1, 2, 3, 4, 8, 6, 4, 11, 12, 13, 14})
		walkCaret(t, h, "wide", "left", []int{13, 12, 11, 10, 6, 8, 10, 3, 2, 1, 0})
		for range 5 {
			must(t, h.Press("shift-right"))
		}
		if c := caretOf(h, "wide"); c.caret != 8 || c.anchor != 0 {
			t.Fatalf("direction %v: visual selection %+v", dir, c)
		}
		must(t, h.Press("backspace"))
		if value != "ג def" {
			t.Fatalf("direction %v: deletion left %q", dir, value)
		}

		long, paragraph := "abcdefghijklmnopqrstuvwxyz0123456789", ltr
		if dir == ltr {
			long, paragraph = "אבגדהוזחטיכלמנסעפצקרשתאבגדהוזחטיכלמנסעפצקרשת", rtl
		}
		h.Focus("narrow")
		update(h, root, func() { value = long })
		must(t, h.Press("end"))
		box := contentOf(h, "narrow")
		h.do(func() {
			w := h.w
			x, y, _, _, ok := w.imeRect(len(long), len(long))
			start, _, _, _, _ := w.imeRect(0, 0)
			end := box.X
			if paragraph == ltr {
				end += box.Width
			}
			n := w.presented.byID.get("narrow")
			startHidden := start > box.X+box.Width
			if paragraph == ltr {
				startHidden = start < box.X
			}
			if !ok || !within(x, end, 3) || !within(x, n.caret.X, 1) || !within(y, n.caret.Y, 1) || !startHidden {
				t.Errorf("direction %v: scrolled paragraph %v, start %g, caret %v, IME (%g,%g), box %v",
					dir, paragraph, start, n.caret, x, y, box)
			}
		})
		must(t, h.Press("home"))
		if c := caretOf(h, "narrow"); c.caret != 0 || !within(c.x, startEdge(box, paragraph), 1) {
			t.Fatalf("direction %v: revealed start %+v, box %v", dir, c, box)
		}
	}
	noErrors(t, h)
}

func TestDirectionalEditorCompletionPlacement(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	const width, height = 470, 230
	const id = "root/editor"
	value, x := "", float32(150)
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(Editor("editor", value).OnChange(func(_ *Cx, s string) { value = s }).Absolute().Left(x).Top(20).Width(100).Height(65).
			Complete(wordCompleter("Alpha", "Beta")))
	})
	h := NewHeadless(root, HeadlessOptions{Width: width, Height: height, verifyIncremental: true})
	defer h.Close()
	h.Focus(id)
	must(t, h.Press("ctrl-space"))
	check := func(side LayoutDirection) {
		t.Helper()
		popup := mustBounds(t, h, id+"/completions")
		h.do(func() {
			w := h.w
			b := builder{w: w, f: w.presented, th: w.app.theme, fonts: w.app.fonts, scale: w.scale}
			c := b.editorCaretRect(w.presented.byID.get(id))
			if !near(startEdge(popup, side), startEdge(c, side)) || !within(popup.Y, c.Y+c.Height+2, 1) ||
				popup.X < 0 || popup.X+popup.Width > width {
				t.Errorf("completion popup %v, caret %v, want aligned on direction %v", popup, c, side)
			}
		})
		if h.Focused() != id {
			t.Fatalf("completion took focus: %q", h.Focused())
		}
	}
	check(ltr)
	setTestWindowDirection(h, rtl)
	check(rtl)
	must(t, h.Press("escape"))

	// A narrow visible area just to the right of the RTL caret forces the
	// completion list to flip to the caret's other side.
	h.do(func() { h.w.visible = visibleArea{Rect{210, 0, 260, 230}, true} })
	must(t, h.Press("ctrl-space"))
	check(ltr)
	must(t, h.Press("escape"))
	h.do(func() { h.w.visible = visibleArea{Rect{215, 0, 65, 230}, true} })
	must(t, h.Press("ctrl-space"))
	if popup := mustBounds(t, h, id+"/completions"); popup.X != 215 {
		t.Fatalf("oversize completion layer did not clamp to the visible left edge: %v", popup)
	}
	must(t, h.Press("escape"))

	h.do(func() {
		h.w.visible = nil
		h.w.preeditInput("אב", len("א"))
	})
	h.do(func() {
		w := h.w
		state, ok := w.imeState()
		caret := w.presented.byID.get(id).caret
		x, y, _, height, rectOK := w.imeRect(state.SelStart, state.SelStart)
		if !ok || !rectOK || state.Text != "אב" || state.SelStart != len("א") || state.MarkStart != 0 ||
			state.MarkEnd != len(state.Text) || !within(x, caret.X, 1) || !within(y, caret.Y, 1) || height <= 0 {
			t.Errorf("RTL composition: state %+v, caret %v, IME (%g,%g) h=%g", state, caret, x, y, height)
		}
	})
	noErrors(t, h)
}

func TestDirectionalNumberFieldAndCombobox(t *testing.T) {
	const ltr, rtl = LayoutDirectionLeftToRight, LayoutDirectionRightToLeft
	var value string
	number, selected := 12.0, -1
	options := []string{"A very long option shown only in the suggestion list", "Short"}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Combobox("combo", value, options).OnChange(func(_ *Cx, s string) { value = s }).Absolute().Left(330).Top(12).Width(92).
				OnSelect(func(_ *Cx, i int) { selected = i }),
			NumberField("number", number).Absolute().Left(230).Top(120).Width(125).Min(0).Max(99).
				OnChange(func(_ *Cx, x float64) { number = x }),
		)
	})
	const combo = "root/combo"
	const field = "root/number"
	h := NewHeadless(root, HeadlessOptions{Width: 810, Height: 220, verifyIncremental: true})
	defer h.Close()
	c, _ := agentHello(t, h, agent.CapMutate)
	set := func(id, value string) {
		t.Helper()
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: agent.OpSetValue, Value: []byte(strconv.Quote(value))})
		must(t, err)
	}
	for _, dir := range []LayoutDirection{ltr, rtl} {
		setTestWindowDirection(h, dir)
		h.Focus(combo)
		must(t, h.Press("down"))
		popup := mustBounds(t, h, combo+"/suggestions")
		box := mustBounds(t, h, combo)
		if d := h.Find(combo).Expanded; d == nil || !*d || h.Focused() != combo || popup.Width <= box.Width ||
			!near(startEdge(popup, dir), startEdge(box, dir)) {
			t.Fatalf("direction %v: suggestions %v, anchor %v, focus %q", dir, popup, box, h.Focused())
		}
		must(t, h.Press("down"))
		must(t, h.Press("enter"))
		if selected != 1 || value != options[1] || h.Focused() != combo {
			t.Fatalf("direction %v: suggestions selected %d, value %q, focus %q", dir, selected, value, h.Focused())
		}
		must(t, h.Press("home"))
		walkCaret(t, h, combo, "right", []int{1, 2})
		walkCaret(t, h, combo, "left", []int{1, 0})
		set(combo, "")

		h.Focus(field)
		var up, down Point
		h.do(func() {
			w := h.w
			number := w.presented.byID.get(field)
			up = w.presented.byID.get(field + "-increment").bounds.Center()
			down = w.presented.byID.get(field + "-decrement").bounds.Center()
			if (up.X < number.bounds.X) != (dir == rtl) || up.Y >= down.Y {
				t.Errorf("direction %v: number %v, steppers at %v and %v", dir, number.bounds, up, down)
			}
			n, ed := w.imeField()
			ed.move(0, false)
			box := n.fieldBox()
			x, _, _, _, ok := w.imeRect(0, 0)
			if !ok || !within(x, startEdge(box, dir), 1) {
				t.Errorf("direction %v: numeric IME x=%g, box %v", dir, x, box)
			}
		})
		h.ClickAt(up.X, up.Y)
		if number != 13 || h.Focused() != field {
			t.Fatalf("direction %v: increment button value=%v focus=%q", dir, number, h.Focused())
		}
		h.ClickAt(down.X, down.Y)
		if number != 12 {
			t.Fatalf("direction %v: decrement button value=%v", dir, number)
		}
		must(t, h.Press("home"))
		must(t, h.Press("down"))
		if number != 0 {
			t.Fatalf("direction %v: minimum not clamped, value=%v", dir, number)
		}
		must(t, h.Press("end"))
		must(t, h.Press("up"))
		if n := h.Find(field); number != 99 || n.Value != "99" || n.Min == nil || *n.Min != 0 || n.Max == nil || *n.Max != 99 {
			t.Fatalf("direction %v: number value=%v, semantics %+v", dir, number, n)
		}
		set(field, "12")
		h.do(func() { (*platformHandler)(h.w).AXAction(field, "increment") })
		if number != 13 {
			t.Fatalf("direction %v: AX increment got %v", dir, number)
		}
		h.do(func() { (*platformHandler)(h.w).AXAction(field, "decrement") })
		if number != 12 {
			t.Fatalf("direction %v: AX decrement got %v", dir, number)
		}
	}
	noErrors(t, h)
}
