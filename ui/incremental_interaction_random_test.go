package ui

import (
	"math/rand"
	"strconv"
	"testing"
)

func TestIncrementalRandomObservableInput(t *testing.T) {
	t.Parallel()
	runIncrementalSeeds(t, 20261124, testIncrementalRandomObservableInput)
}

func testIncrementalRandomObservableInput(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	var count Value[int]
	reader := &boundaryCallback{build: func(cx *Cx) Element {
		return Div().ID("row").Row().Height(30).Child(
			Div().ID("press").Size(30).Focusable().
				HoverStyle(func(s *Style) { s.Background(RGB(0x336699)) }).
				ActiveStyle(func(s *Style) { s.Background(RGB(0x224477)) }).
				FocusStyle(func(s *Style) { s.TextColor(RGB(0x226633)) }).
				OnClick(func(*Cx) { count.Update(func(n *int) { *n++ }) }).Child(Text("Go")),
			Text(strconv.Itoa(count.Get(cx))).ID("count"))
	}}
	root := &observedTestView{viewFunc: newView(func(*Cx) Element {
		return Div().Column().Child(reader, Div().Row().Height(30).Child(
			Div().ID("source").Size(30).Draggable("token").
				DraggingStyle(func(s *Style) { s.Opacity(0.5) }),
			Div().ID("target").Size(30).Focusable().
				DragOverStyle(func(s *Style) { s.Background(RGB(0x996633)) }).
				OnDrop(func(_ *Cx, e DropEvent) {
					if e.Data == "token" && e.Source == "source" {
						count.Update(func(n *int) { *n += 2 })
					}
				})),
			Div().ID("scroll").Column().Height(60).OverflowYScroll().
				Child(Div().ID("plain").Height(120).Shrink(0), Div().Height(120).Shrink(0)))
	})}
	h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 160, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	p, err := h.center("row/press")
	must(t, err)
	wantCount := 0
	var wantScroll float32
	scroll := func() {
		dy := float32(16)
		if wantScroll != 0 {
			dy = -dy
		}
		must(t, h.Scroll("scroll", dy))
		wantScroll += dy
	}
	targets := []string{"row/press", "target", "source", "scroll/plain"}
	var order []int
	for step := range incrementalSteps(t, 160) {
		if len(order) == 0 {
			order = rng.Perm(6)
		}
		op := order[0]
		order = order[1:]
		switch op {
		case 0:
			id := targets[rng.Intn(len(targets))]
			must(t, h.Hover(id))
			h.do(func() {
				if !h.w.states[id].hovered {
					t.Errorf("step %d: hovering %q did not set its hover state", step, id)
				}
			})
		case 1:
			h.PressAt(p.X, p.Y)
			h.do(func() {
				if !h.w.states["row/press"].pressed || h.w.focus != "row/press" {
					t.Errorf("step %d: button not pressed and focused in its own frame", step)
				}
			})
			if rng.Intn(2) == 0 {
				scroll() // full frame while the pointer remains captured
			}
			h.ReleaseAt(p.X, p.Y)
			wantCount++
		case 2:
			key := "tab"
			if rng.Intn(2) == 0 {
				key = "shift-tab"
			}
			before := h.Focused()
			must(t, h.Press(key))
			if after := h.Focused(); after == "" || after == before {
				t.Fatalf("step %d: %s did not move focus from %q, got %q", step, key, before, after)
			}
		case 3:
			must(t, h.StartDrag("source"))
			must(t, h.DragOver("target"))
			if rng.Intn(2) == 0 {
				scroll() // check both drag styles against a full reference frame
			}
			h.Drop()
			wantCount += 2
		case 4:
			scroll()
		case 5:
			h.HoverAt(200, 150) // leave all named nodes without leaving the window
			h.do(func() { count.Update(func(n *int) { *n++ }) })
			wantCount++
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("seed %d step %d op %d: %v", seed, step, op, errs)
		}
		h.do(func() {
			label := h.w.presented.byID.get("row/count")
			if label == nil || label.text != strconv.Itoa(wantCount) {
				t.Errorf("step %d op %d: missing or stale count label, want %d", step, op, wantCount)
			}
			if y := h.w.states["scroll"].scroll.Y; y != wantScroll || h.w.states["row/press"].pressed {
				t.Errorf("step %d op %d: scroll=%v, want %v and a released button", step, op, y, wantScroll)
			}
		})
		if t.Failed() {
			return
		}
	}
}
