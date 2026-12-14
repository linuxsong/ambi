package ui

import (
	"slices"
	"strconv"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func deepHoverBranches(depth int) ([]string, []string) {
	a, b := make([]string, depth), make([]string, depth)
	for i := range depth {
		a[i] = "a" + strconv.Itoa(i)
		b[i] = "b" + strconv.Itoa(i)
	}
	return a, b
}

func TestHoverDeepChainChanges(t *testing.T) {
	const depth = 2048
	old, next := deepHoverBranches(depth)
	copy(next[3:], old[3:])
	left, entered := hoverChanges(old, next)
	if !slices.Equal(left, old[:3]) || !slices.Equal(entered, next[:3]) {
		t.Fatalf("unexpected work for sibling branches: left=%d entered=%d", len(left), len(entered))
	}

	f := &frame{byID: nodeIndex{base: make(map[string]*node)}}
	w := &windowRuntime{app: newApp(nil, nil), presented: f, states: make(map[string]*elemState), commitPhase: phaseInternal}
	w.nextGen()
	for _, id := range old {
		w.state(id)
		f.byID.base[id] = &node{nodeBuild: &nodeBuild{id: id, pointer: &pointerSpec{onLeave: func(*Cx, PointerEvent) {}}}}
	}
	for _, id := range entered {
		f.byID.base[id] = &node{nodeBuild: &nodeBuild{id: id, buildFlags: nodeHoverStyle}}
	}
	w.setHoverChain(old)
	w.ensureDownPointer(0, PointerMouse, true, Point{}, platform.PointerEvent{Button: platform.PointerButtonPrimary}, nil).ownerID = entered[1]
	w.setHoverChain(next)
	w.setHoverChain(next)
	for _, id := range entered {
		st := w.states[id]
		if st == nil || st.seen != w.gen || st.pressed != (id == entered[1]) || st.ver != 1 {
			t.Fatalf("incorrect initial state for %s", id)
		}
	}
	if len(w.postCommit) != len(left) {
		t.Fatalf("queued %d leave callbacks, want %d", len(w.postCommit), len(left))
	}
	for i, ev := range w.postCommit {
		if ev.id != left[i] {
			t.Errorf("leave %d = %s, want %s", i, ev.id, left[i])
		}
	}
	for i, id := range old {
		st := w.states[id]
		if st.hovered != (i >= 3) || i >= 3 && st.ver != 1 || !w.states[next[i]].hovered {
			t.Fatalf("unexpected hover change at depth %d", i)
		}
	}
}

func BenchmarkHoverDeepChainSwitch(b *testing.B) {
	for _, depth := range []int{512, 1024, 2048} {
		b.Run(strconv.Itoa(depth), func(b *testing.B) {
			first, second := deepHoverBranches(depth)
			w := &windowRuntime{presented: &frame{}, hoverChain: first}
			b.ReportAllocs()
			for b.Loop() {
				w.setHoverChain(second)
				w.setHoverChain(first)
			}
		})
	}
}
