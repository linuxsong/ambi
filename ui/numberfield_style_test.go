package ui

import "testing"

func TestNumberFieldRowStateStyles(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		base, hover, active, disabled := RGB(0x010203), RGB(0x040506), RGB(0x070809), RGB(0x0a0b0c)
		border, focus := RGB(0x123456), RGB(0xabcdef)
		var tint Value[Color]
		tint.Set(base)
		field := func(id string) *NumberFieldElement {
			return NumberField(id, 80).Invalid(true).Border(1, border).Background(base).BackgroundFrom(&tint).
				HoverStyle(func(s *Style) { s.Background(hover) }).
				FocusStyle(func(s *Style) { s.BorderColor(focus).Width(180) }).
				ActiveStyle(func(s *Style) { s.Background(active) }).
				DisabledStyle(func(s *Style) { s.Background(disabled) })
		}
		h := headless(t, newView(func(*Cx) Element {
			return Column(field("port"), field("off").Disabled(true)).ID("form")
		}))
		const id = "form/port"
		check := func(id string, bg, outline Color) {
			t.Helper()
			h.do(func() {
				f := h.w.presented
				n := f.byID.get(id)
				row := f.parent(n)
				s := f.effectiveStyle(row)
				if n.role != RoleSpinButton || row.id != "" || s.bg != bg || s.borderC != outline {
					t.Errorf("%s: role=%s row ID=%q bg=%v border=%v, want %v %v", id, n.role, row.id, s.bg, s.borderC, bg, outline)
				}
				if f.effectiveStyle(n).borderC != h.w.nodeTheme(n).Danger {
					t.Errorf("%s: row style replaced the invalid spin button border", id)
				}
				if !row.hasPaintBindings() || n.hasPaintBindings() || (f.paintStateMask(row)&sBg != 0) != (bg != base) {
					t.Errorf("%s: incorrect row binding or state mask %x", id, f.paintStateMask(row))
				}
				if (s.width.v == 180) != (outline == focus) {
					t.Errorf("%s: row width=%v, focus=%v", id, s.width, outline == focus)
				}
			})
		}
		check(id, base, border)
		h.Focus(id)
		check(id, base, focus)
		must(t, h.Hover(id))
		check(id, hover, focus)
		p, err := h.center(id)
		must(t, err)
		h.PressAt(p.X, p.Y)
		check(id, active, focus)
		h.MoveAt(350, 240)
		check(id, base, focus)
		h.MoveAt(p.X, p.Y)
		check(id, active, focus)
		h.ReleaseAt(p.X, p.Y)
		check(id, hover, focus)
		h.Focus("")
		check(id, hover, border)
		must(t, h.Hover("form/off"))
		check(id, base, border)
		check("form/off", disabled, border)
		noErrors(t, h)
	})
}
