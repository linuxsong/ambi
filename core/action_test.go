package core

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestCapabilityAndErrorStrings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		c    Capability
		want string
	}{
		{Read, "read"},
		{Interact, "interact"},
		{Mutate, "mutate"},
		{Sensitive, "sensitive"},
		{Capability(99), "sensitive"},
	}
	for _, tc := range cases {
		if got := tc.c.String(); got != tc.want {
			t.Fatalf("Capability(%d).String() = %q, want %q", tc.c, got, tc.want)
		}
	}
	if got := (ErrNoHandler{Action: "file.open"}).Error(); got != "core: no handler for action file.open" {
		t.Fatalf("ErrNoHandler.Error() = %q", got)
	}
}

func TestActionNilSafetyAndDecoder(t *testing.T) {
	t.Parallel()
	var nilAct *Action
	if nilAct.Name() != "" || nilAct.actionName() != "" || nilAct.actionCap() != Read || nilAct.actionArg() != nil || nilAct.actionMeta() != nil {
		t.Fatal("nil *Action methods did not return safe zero values")
	}
	if h := nilAct.Handle(func(*Cx) error { return nil }); h.valid() {
		t.Fatal("nil *Action.Handle must be invalid")
	}

	var nilOf *ActionOf[int]
	if nilOf.Name() != "" || nilOf.actionMeta() != nil {
		t.Fatal("nil *ActionOf methods did not return safe zero values")
	}
	if call := nilOf.With(3); !isEmptyActionCall(call) {
		t.Fatal("nil *ActionOf.With must return empty ActionCall")
	}
	if h := nilOf.Handle(func(*Cx, int) error { return nil }); h.valid() {
		t.Fatal("nil *ActionOf.Handle must be invalid")
	}

	// Empty names must not panic so package-level declarations remain safe.
	emptyAct := NewAction("", Read)
	emptyOf := NewActionOf[int]("", Mutate)
	if !isEmptyActionCall(emptyOf.With(1)) {
		t.Fatal("unnamed ActionOf.With must be empty")
	}
	if emptyAct.Handle(func(*Cx) error { return nil }).valid() {
		t.Fatal("unnamed Action.Handle must be invalid")
	}
	if emptyOf.Handle(func(*Cx, int) error { return nil }).valid() {
		t.Fatal("unnamed ActionOf.Handle must be invalid")
	}
	save := NewAction("file.save", Mutate)
	if save.Handle(nil).valid() {
		t.Fatal("nil callback Action.Handle must be invalid")
	}
	if save.actionCap() != Mutate || save.actionName() != "file.save" || save.actionArg() != nil {
		t.Fatalf("save metadata mismatch: %v %q %v", save.actionCap(), save.actionName(), save.actionArg())
	}
	var ran bool
	hSave := save.Handle(func(*Cx) error {
		ran = true
		return nil
	})
	if !hSave.valid() {
		t.Fatal("valid Action.Handle reported invalid")
	}
	if err := hSave.run(nil, nil); err != nil || !ran {
		t.Fatalf("Action.Handle run = (%v, %v)", err, ran)
	}

	setCount := NewActionOf[int]("counter.set", Mutate)
	if setCount.Handle(nil).valid() {
		t.Fatal("nil callback ActionOf.Handle must be invalid")
	}
	var gotVal int
	hCount := setCount.Handle(func(_ *Cx, v int) error {
		gotVal = v
		return nil
	})
	if err := hCount.run(nil, typedActionArg[int]{value: 42}); err != nil || gotVal != 42 {
		t.Fatalf("ActionOf.Handle typed run = (%v, %d)", err, gotVal)
	}
	if err := hCount.run(nil, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ActionOf.Handle nil arg err = %v, want ErrInvalidInput", err)
	}
	if err := hCount.run(nil, "wrong"); err == nil || !strings.Contains(err.Error(), "argument has type string") {
		t.Fatalf("ActionOf.Handle wrong arg type err = %v", err)
	}
	if c := setCount.With(7); c.Name() != "counter.set" || c.actionName() != "counter.set" || c.actionCap() != Mutate || c.actionMeta() != setCount.meta {
		t.Fatalf("argCall accessors mismatch: %+v", c)
	}

	// Non-nullable decoder branches.
	decodeInt := func(raw []byte, dst any) error {
		n, err := strconv.Atoi(string(raw))
		if err != nil {
			return err
		}
		*dst.(*int) = n
		return nil
	}
	if _, err := setCount.meta.decode(nil, decodeInt); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "missing argument") {
		t.Fatalf("empty raw decode err = %v", err)
	}
	if _, err := setCount.meta.decode([]byte("null"), decodeInt); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "missing argument") {
		t.Fatalf("non-nullable null decode err = %v", err)
	}
	if _, err := setCount.meta.decode([]byte("12"), nil); !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "missing decoder") {
		t.Fatalf("nil decoder err = %v", err)
	}
	if _, err := setCount.meta.decode([]byte("abc"), decodeInt); err == nil || !strings.Contains(err.Error(), "bad argument") {
		t.Fatalf("bad argument decode err = %v", err)
	}
	decoded, err := setCount.meta.decode([]byte("19"), decodeInt)
	if err != nil {
		t.Fatalf("valid decode err = %v", err)
	}
	if ta, ok := decoded.(typedActionArg[int]); !ok || ta.value != 19 {
		t.Fatalf("decoded = %#v, want typedActionArg[int]{19}", decoded)
	}

	// Nullable Kind allows "null" to pass through to decodeArg.
	nullableCases := []struct {
		name string
		meta *actionMeta
	}{
		{name: "pointer", meta: NewActionOf[*int]("opt.ptr", Read).meta},
		{name: "slice", meta: NewActionOf[[]string]("opt.slice", Read).meta},
		{name: "map", meta: NewActionOf[map[string]int]("opt.map", Read).meta},
		{name: "interface", meta: NewActionOf[any]("opt.any", Read).meta},
	}
	for _, tc := range nullableCases {
		called := false
		_, err := tc.meta.decode([]byte("null"), func(raw []byte, dst any) error {
			called = true
			return nil
		})
		if err != nil || !called {
			t.Fatalf("%s null decode = (%v, called=%v), want (nil, true)", tc.name, err, called)
		}
	}
	if nullableKind(nil) {
		t.Fatal("nullableKind(nil) must be false")
	}
	if rawArgMissing(nil, nil) {
		t.Fatal("rawArgMissing(nil, nil) must be false")
	}
	var unwrappedErr actionArgError
	_, err = setCount.meta.decode([]byte("   "), decodeInt)
	if !errors.As(err, &unwrappedErr) || unwrappedErr.Error() == "" || unwrappedErr.Unwrap() == nil {
		t.Fatalf("expected actionArgError wrapper, got %#v", err)
	}
}

func TestAppActionRegistryAndIsolation(t *testing.T) {
	t.Parallel()
	var nilApp *App
	nilApp.RegisterActions(NewAction("a", Read))
	nilApp.On(NewAction("a", Read).Handle(func(*Cx) error { return nil }))
	nilApp.recordAppError(errors.New("ignored"))
	if nilApp.resolveAction("a", actionSkip{}) != nil {
		t.Fatal("nil App resolveAction must return nil")
	}

	app1 := NewApp()
	app2 := NewApp()
	defer app1.closeApp()
	defer app2.closeApp()

	a1 := NewAction("doc.save", Mutate)
	a2 := NewAction("doc.save", Sensitive) // same name, distinct meta
	unnamed := NewAction("", Read)
	var typedNil *Action

	// RegisterActions skips nil/typed-nil, records conflict/unnamed errors, keeps valid entries.
	app1.RegisterActions(nil, typedNil, unnamed, a1, a2)
	if len(app1.errLedger.entries) != 2 {
		t.Fatalf("expected 2 diagnostics (unnamed + conflict), got %v", app1.errLedger.entries)
	}
	if app1.resolveAction("doc.save", actionSkip{}) != a1.meta {
		t.Fatal("app1 should keep first registered descriptor")
	}
	// app2 is completely isolated from app1.
	app2.RegisterActions(a2)
	if len(app2.errLedger.entries) != 0 || app2.resolveAction("doc.save", actionSkip{}) != a2.meta {
		t.Fatalf("app2 should register distinct descriptor independently: diags=%v", app2.errLedger.entries)
	}
	countAct := NewActionOf[int]("count.inc", Mutate)
	app2.On(countAct.Handle(func(*Cx, int) error { return nil }))
	if app2.resolveAction("count.inc", actionSkip{}) != countAct.meta {
		t.Fatal("resolveAction should resolve handler-only ActionOf descriptor")
	}
	app2.RegisterActions(NewActionOf[int]("count.reg", Read))
	if app2.resolveAction("count.reg", actionSkip{}) == nil {
		t.Fatal("RegisterActions should accept *ActionOf[T] descriptor")
	}

	// App.On: invalid handlers recorded without polluting actionHandlers/actions.
	app1.On(ActionHandler{})
	app1.On(unnamed.Handle(func(*Cx) error { return nil }))
	app1.On(a1.Handle(nil))
	if len(app1.actionHandlers) != 0 {
		t.Fatalf("invalid handlers must not populate actionHandlers: %v", app1.actionHandlers)
	}
	if len(app1.errLedger.entries) != 5 {
		t.Fatalf("expected 5 diagnostics after invalid handlers, got %v", app1.errLedger.entries)
	}

	// App.On: conflicting descriptor instance rejected without overwriting existing handler.
	calls := 0
	hFirst := a1.Handle(func(*Cx) error { calls = 1; return nil })
	hReplace := a1.Handle(func(*Cx) error { calls = 2; return nil })
	app1.On(hFirst)
	app1.On(a2.Handle(func(*Cx) error { calls = 99; return nil }))
	if len(app1.errLedger.entries) != 6 {
		t.Fatalf("expected conflict diagnostic for App.On, got %v", app1.errLedger.entries)
	}
	if err := app1.actionHandlers["doc.save"].run(nil, nil); err != nil || calls != 1 {
		t.Fatalf("conflict must not overwrite handler: err=%v calls=%d", err, calls)
	}

	// App.On: same meta instance replaces handler cleanly.
	app1.On(hReplace)
	if err := app1.actionHandlers["doc.save"].run(nil, nil); err != nil || calls != 2 {
		t.Fatalf("same-meta handler replacement failed: err=%v calls=%d", err, calls)
	}

	// closeApp clears bindings, actions, and actionHandlers.
	_ = app1.BindKeys(Key("mod-s", a1))
	app1.closeApp()
	if app1.bindings != nil || app1.actions != nil || app1.actionHandlers != nil {
		t.Fatal("closeApp must clear bindings, actions, and actionHandlers")
	}
}

func TestAppActionAndKeyWritePhaseGuards(t *testing.T) {
	t.Parallel()
	act := NewAction("nav.next", Interact)
	h := act.Handle(func(*Cx) error { return nil })
	b := Key("mod-n", act)

	for _, phase := range []framePhase{phaseBuild, phaseVerifyReadOnly} {
		ops := []struct {
			name string
			fn   func(a *App)
		}{
			{name: "RegisterActions", fn: func(a *App) { a.RegisterActions(act) }},
			{name: "On", fn: func(a *App) { a.On(h) }},
			{name: "BindKeys", fn: func(a *App) { _ = a.BindKeys(b) }},
			{name: "SetKeyBindings", fn: func(a *App) { _ = a.SetKeyBindings(b) }},
		}
		for _, op := range ops {
			t.Run(phase.String()+"/"+op.name, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				app.phase = phase
				defer func() {
					r := recover()
					if r == nil {
						t.Fatalf("%s during %s did not panic", op.name, phase)
					}
					if _, ok := r.(lifecyclePhaseError); !ok {
						t.Fatalf("unexpected panic type %T: %v", r, r)
					}
				}()
				op.fn(app)
			})
		}
	}

	// checkScopedAction nil meta is a no-op; empty meta name errors.
	app := NewApp()
	if err := app.checkScopedAction(nil, actionSkip{}, nil); err != nil {
		t.Fatalf("checkScopedAction(nil) = %v", err)
	}
	if err := app.checkScopedAction(unnamedActionMeta, actionSkip{}, nil); err == nil {
		t.Fatal("checkScopedAction(unnamed) expected error")
	}
}

func TestAppActionConflictsWithoutRegisteredShadowing(t *testing.T) {
	t.Parallel()

	t.Run("handler-only conflict", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		a1 := NewAction("item.open", Read)
		a2 := NewAction("item.open", Mutate)
		calls := 0
		app.On(a1.Handle(func(*Cx) error { calls = 1; return nil }))
		app.On(a2.Handle(func(*Cx) error { calls = 2; return nil }))
		if len(app.errLedger.entries) != 1 || !strings.Contains(app.errLedger.entries[0].Error(), "conflicting definitions") {
			t.Fatalf("expected 1 conflict diagnostic, got %v", app.errLedger.entries)
		}
		if err := app.actionHandlers["item.open"].run(nil, nil); err != nil || calls != 1 {
			t.Fatalf("conflict overwrote original handler: err=%v calls=%d", err, calls)
		}
		if app.resolveAction("item.open", actionSkip{}) != a1.meta {
			t.Fatal("active descriptor changed after rejected handler conflict")
		}
	})

	t.Run("binding-only conflict", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		a1 := NewAction("item.delete", Sensitive)
		a2 := NewAction("item.delete", Read)
		if err := app.BindKeys(Key("mod-d", a1)); err != nil {
			t.Fatalf("BindKeys err = %v", err)
		}
		app.On(a2.Handle(func(*Cx) error { return nil }))
		app.RegisterActions(a2)
		if len(app.errLedger.entries) != 2 {
			t.Fatalf("expected 2 conflict diagnostics (On + RegisterActions), got %v", app.errLedger.entries)
		}
		if _, exists := app.actionHandlers["item.delete"]; exists {
			t.Fatal("conflicting App.On must not insert handler")
		}
		if app.resolveAction("item.delete", actionSkip{}) != a1.meta {
			t.Fatal("active descriptor changed after rejected conflicts")
		}
	})

	t.Run("register-after-handler conflict", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		a1 := NewAction("item.rename", Mutate)
		a2 := NewAction("item.rename", Interact)
		app.On(a1.Handle(func(*Cx) error { return nil }))
		app.RegisterActions(a2)
		if err := app.SetKeyBindings(Key("mod-r", a2)); err == nil || !strings.Contains(err.Error(), "conflicting definitions") {
			t.Fatalf("SetKeyBindings expected conflict against handler, got %v", err)
		}
		preview := app.PreviewKeyBindings(Key("mod-r", a2))
		if len(preview.KeyBindings()) != 0 {
			t.Fatalf("PreviewKeyBindings must reject conflict against handler, got %+v", preview.KeyBindings())
		}
		if len(app.errLedger.entries) != 2 {
			t.Fatalf("expected 2 diagnostics (RegisterActions + SetKeyBindings; Preview zero side effect), got %v", app.errLedger.entries)
		}
		if app.resolveAction("item.rename", actionSkip{}) != a1.meta {
			t.Fatal("active descriptor changed after rejected register/bind conflicts")
		}
	})
}
