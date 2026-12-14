package ui

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestComboboxSuggestionRefresh(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		options := []string{"Alpha", "Beta"}
		var value string
		var selected []int
		v := newView(func(*Cx) Element {
			return Combobox("q", value, options).
				OnChange(func(_ *Cx, text string) { value = text }).
				OnSelect(func(_ *Cx, i int) { selected = append(selected, i) })
		})
		h := headless(t, v)
		h.Focus("q")
		first := func() *SemNode {
			t.Helper()
			list := h.Find("q/suggestions")
			if list == nil || len(list.Children) != 2 {
				t.Fatalf("unexpected suggestion list: %+v", list)
			}
			return list.Children[0]
		}

		// A result can be replaced in place even while the pointer is down.
		pressKeys(t, h, "down")
		old := first()
		p, err := h.center(old.ID)
		must(t, err)
		pointer := func(phase platform.PointerPhase) {
			var btn platform.PointerButton
			if phase == platform.PointerDown || phase == platform.PointerUp {
				btn = platform.PointerButtonPrimary
			}
			h.do(func() {
				h.w.pointer(platform.PointerEvent{Phase: phase, Primary: true, X: p.X, Y: p.Y, Button: btn, Clicks: 1})
			})
		}
		pointer(platform.PointerMove)
		pointer(platform.PointerDown)
		h.do(func() {
			if cap := h.w.activeCaptureID(); cap != old.ID {
				t.Errorf("captured %q, want %q", cap, old.ID)
			}
		})
		update(h, v, func() { options[0] = "Gamma" })
		pointer(platform.PointerUp)
		if value != "" || len(selected) != 0 || h.Focused() != "q" {
			t.Fatalf("stale press accepted %q, selections %v, focus %s", value, selected, h.Focused())
		}
		if row := first(); row.ID == old.ID || row.Label != "Gamma" || row.Selected {
			t.Fatalf("replacement row inherited old identity or highlight: %+v", row)
		}

		// A new highlight must not transfer to the same position on reorder.
		pressKeys(t, h, "down")
		if !first().Selected {
			t.Fatal("Down did not highlight the replacement")
		}
		update(h, v, func() { options = []string{"Beta", "Gamma"} })
		pressKeys(t, h, "enter")
		if value != "" || len(selected) != 0 {
			t.Fatalf("stale highlight accepted %q, selections %v", value, selected)
		}

		// Equal snapshots keep a pending interaction, even with a new slice.
		pressKeys(t, h, "down")
		update(h, v, func() { options = slices.Clone(options) })
		pressKeys(t, h, "enter")
		if value != "Beta" || !slices.Equal(selected, []int{0}) {
			t.Fatalf("unchanged results accepted %q, selections %v", value, selected)
		}
		pressKeys(t, h, "down")
		update(h, v, func() { options = []string{"Delta", "Epsilon"} })
		must(t, h.Click(first().ID))
		if value != "Delta" || !slices.Equal(selected, []int{0, 0}) {
			t.Fatalf("fresh click accepted %q, selections %v", value, selected)
		}
		noErrors(t, h)
	})
}
