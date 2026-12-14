package ui

import "testing"

func TestIncrementalViewsRenderAgainDuringListRelayout(t *testing.T) {
	for _, verify := range []bool{false, true} {
		name := "normal"
		if verify {
			name = "verified"
		}
		t.Run(name, func(t *testing.T) {
			showList, changed := false, false
			label := "first pass"
			var rendered []uint64
			child := newView(func(cx *Cx) Element {
				rendered = append(rendered, cx.w.gen)
				return Text(label).ID("label")
			})
			root := newView(func(cx *Cx) Element {
				d := Div().ID("root").Column().Child(Embed(child))
				if showList {
					d.Child(List("list", Slice([]string{"row"}, func(s string) string { return s }),
						func(cx *Cx, item string, _ int) Element {
							if !changed {
								changed, label = true, "second pass"
								cx.NotifyView(child)
							}
							return Text(item)
						}).RowHeight(20).Height(60))
				}
				return d
			})
			h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 150, verifyIncremental: verify})
			defer h.Close()
			var f *frame
			var err error
			h.do(func() {
				showList = true
				h.w.dirtyView(h.w.views[root])
				h.w.dirtyView(h.w.views[child])
				// The new List discovers its viewport in pass one. Its row
				// callback invalidates the already built child for pass two,
				// which renders again without advancing the frame generation.
				f, err = h.w.buildFrame()
			})
			if err != nil {
				t.Fatal(err)
			}
			noErrors(t, h)
			if len(rendered) != 3 || rendered[1] != rendered[2] {
				t.Fatalf("did not render twice in one generation: %v", rendered)
			}
			if f == nil || f.byID.get("root/label").text != "second pass" {
				t.Fatal("relayout reused the first Render's stale subtree")
			}
		})
	}
}
