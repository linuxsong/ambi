package ui

import (
	"reflect"
	"testing"
)

type observedMixedState struct {
	*Value[int]
	label string
}

type observedMixedComponent struct {
	ComponentBase
	Observed
	state *observedMixedState
}

func (c *observedMixedComponent) Build(*Cx) Element {
	return c.state.editor()
}

type observedMixedKeyedComponent struct {
	ComponentBase
	Observed
}

func (*observedMixedKeyedComponent) Build(cx *Cx) Element {
	return KeyedState[observedMixedState](cx, "state").editor()
}

func (s *observedMixedState) editor() Element {
	return Div().ID("edit").OnClick(func(cx *Cx) {
		s.label = "updated"
		cx.Notify()
	}).Child(Text(s.label).ID("label"))
}

func TestObservedSkipRejectsPromotedMarkers(t *testing.T) {
	for _, kind := range []string{"prop", "keyed"} {
		t.Run(kind, func(t *testing.T) {
			s := &observedMixedState{}
			h := headless(t, newView(func(*Cx) Element {
				if kind == "prop" {
					return &observedMixedComponent{state: s}
				}
				return &observedMixedKeyedComponent{}
			}))
			noErrors(t, h)
			axAction(h, "edit", "press")
			noErrors(t, h)
			if got := presentedNode(h, "edit/label").text; got != "updated" {
				t.Fatalf("plain field after Notify = %q", got)
			}
		})
	}
	type mixed struct {
		Value[int]
		label string
	}
	if isObservableKeyedStateType(reflect.TypeFor[mixed]()) || isObservableKeyedStateType(reflect.TypeFor[observedMixedState]()) {
		t.Error("promoted marker bypassed the KeyedState field audit")
	}
}

func TestObservedSizeChangeFitsFirstFrame(t *testing.T) {
	for _, source := range []string{"value", "derived"} {
		t.Run(source, func(t *testing.T) {
			var fit Value[Size]
			var size ReadSource[Size] = &fit
			if source == "derived" {
				size = Derive(func(at ReadContext) Size { return fit.Get(at) })
			}
			v := &obsViewFunc{viewFunc: viewFunc{fn: func(cx *Cx) Element {
				s := size.Get(cx)
				return Div().ID("root").Column().OnSizeChange(func(_ *Cx, s Size) { fit.Set(s) }).
					Child(Div().ID("fill").Width(s.Width / 2).Height(s.Height / 2))
			}}}
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
			t.Cleanup(h.Close)
			noErrors(t, h)
			if b, _ := h.bounds("root/fill"); b.Width != 200 || b.Height != 150 || frames(h) != 1 {
				t.Fatalf("got %+v after %d frames, want 200x150 in one frame", b, frames(h))
			}
		})
	}
}
