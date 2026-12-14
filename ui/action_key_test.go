package ui

import "testing"

func TestActionOfInvalidKeyBindings(t *testing.T) {
	for name, action := range map[string]*ActionOf[int]{
		"nil": nil, "zero": {}, "unnamed": NewActionOf[int]("", Mutate),
	} {
		t.Run(name, func(t *testing.T) {
			got := 0
			good := NewActionOf[int]("test.named", Interact)
			bad := action.With(1)
			if bad.Name() != "" {
				t.Fatalf("invalid call name = %q", bad.Name())
			}
			h := headless(t, newView(func(*Cx) Element {
				return Div().ID("root").
					On(action.Handle(func(*Cx, int) error { got++; return nil })).
					On(good.Handle(func(_ *Cx, v int) error { got += v; return nil }))
			}))
			var bindErr, setErr error
			var bindings, uses []KeyUse
			var registered bool
			h.Run(func(a *App) {
				a.RegisterActions(action)
				bindErr = a.BindKeys(Key("f5", bad))
				bindings = a.KeyBindings()
				registered = a.lookupAction("") != nil
			})
			if bindErr == nil || len(bindings) != 0 || registered {
				t.Fatalf("BindKeys error = %v, bindings = %v, registered = %v", bindErr, bindings, registered)
			}
			must(t, h.Press("f5"))
			if err := h.Dispatch(bad); err == nil || got != 0 {
				t.Fatalf("invalid dispatch error = %v, got = %d", err, got)
			}
			h.Run(func(a *App) {
				setErr = a.SetKeyBindings(Keystroke{Key: "f5"}.Bind(bad), Key("f6", good.With(42)))
				bindings, uses = a.KeyBindings(), a.KeyUses(Keystroke{Key: "f5"})
			})
			if setErr == nil || len(uses) != 0 || len(bindings) != 1 || bindings[0].Action.Name() != good.Name() {
				t.Fatalf("SetKeyBindings error = %v, bindings = %v, uses = %v", setErr, bindings, uses)
			}
			pressKeys(t, h, "f5", "f6")
			if got != 42 {
				t.Fatalf("dispatch result = %d, want 42", got)
			}
		})
	}
}
