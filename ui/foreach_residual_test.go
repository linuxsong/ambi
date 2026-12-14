package ui

import (
	"fmt"
	"testing"
)

func TestForEachReappearingRowKeepsStateAndSubscription(t *testing.T) {
	m := NewModel(func(it feRowData) string { return it.id }, feRowData{id: "a", val: 1})
	width := float32(100)
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("watch").Width(width).Height(10).OnSizeChange(func(cx *Cx, s Size) {
				if s.Width == 120 {
					m.Append(feRowData{id: "a", val: 2})
					cx.Notify()
				}
			}),
			ForEach(m, func(cx *Cx, it feRowData) Element {
				first := KeyedState[int](cx, "first")
				if *first == 0 {
					*first = it.val
				}
				return Text(fmt.Sprintf("%d/%d", *first, it.val)).ID("label")
			}),
		)
	})
	h := headless(t, root)
	noErrors(t, h)
	update(h, root, func() {
		width = 120
		m.RemoveByKey("a")
	})
	noErrors(t, h)
	if got := presentedNode(h, "root/a/label").text; got != "1/2" {
		t.Fatalf("after reappearance got %s, want 1/2", got)
	}
	h.Run(func(*App) { m.Set(0, feRowData{id: "a", val: 3}) })
	noErrors(t, h)
	if got := presentedNode(h, "root/a/label").text; got != "1/3" {
		t.Fatalf("after row update got %s, want 1/3", got)
	}
}

func TestForEachRetainedRadioTarget(t *testing.T) {
	for _, edit := range []string{"update", "splice"} {
		t.Run(edit, func(t *testing.T) {
			m := NewModel(func(it feRowData) string { return it.id }, feRowData{id: "a"}, feRowData{id: "b"})
			version, picked := 1, 0
			choices := newView(func(*Cx) Element { return Radio("pick", 1).Text("Pick") })
			root := newView(func(*Cx) Element {
				v := version
				return Div().ID("root").Column().Child(ForEach(m, func(_ *Cx, it feRowData) Element {
					if it.id != "a" {
						return Text(it.label)
					}
					return RadioGroup("group", 0).Label("Choose").
						OnSelect(func(*Cx, int) { picked = v }).Child(Embed(choices))
				}))
			})
			h := headless(t, root)
			noErrors(t, h)
			update(h, root, func() { version = 2 })
			noErrors(t, h)
			h.Run(func(*App) {
				if edit == "update" {
					m.Set(1, feRowData{id: "b", label: "changed"})
				} else {
					m.Append(feRowData{id: "c"})
				}
			})
			noErrors(t, h)
			axAction(h, "root/a/group/pick", "press")
			if picked != 2 {
				t.Fatalf("Radio called handler version %d, want 2", picked)
			}
		})
	}
}
