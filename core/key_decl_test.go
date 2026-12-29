package core

import (
	"errors"
	"math"
	"strings"
	"testing"
)

type testActionPayload struct {
	ID int
}

func TestDivKeyAndActionFluentMethods(t *testing.T) {
	t.Parallel()
	var nilDiv *DivElement
	if nilDiv.Focusable(true) != nil ||
		nilDiv.OnKeyDown(func(*Cx, KeyEvent) bool { return false }) != nil ||
		nilDiv.On(ActionHandler{}) != nil ||
		nilDiv.Action(NewAction("x", Read)) != nil {
		t.Fatal("nil *DivElement fluent methods must return nil")
	}

	act := NewAction("item.open", Interact)
	unnamed := NewAction("", Read)
	kh := func(*Cx, KeyEvent) bool { return true }
	h1 := act.Handle(func(*Cx) error { return nil })
	h2 := act.Handle(func(*Cx) error { return nil })

	d := Div()
	// Clearing on nil interact must not allocate divInteract.
	if d.OnKeyDown(nil).Action(nil).Action(unnamed).On(ActionHandler{}).interact != nil {
		t.Fatal("empty/invalid calls must not allocate divInteract")
	}
	d.OnKeyDown(kh)
	if d.interact == nil || d.interact.onKeyDown == nil {
		t.Fatal("OnKeyDown did not store handler")
	}
	d.OnKeyDown(nil)
	if d.interact != nil {
		t.Fatal("clearing sole OnKeyDown must prune divInteract to nil")
	}

	d.Action(act)
	if d.interact == nil || d.interact.actionCall != act {
		t.Fatal("Action did not store call")
	}
	d.Action(unnamed)
	if d.interact != nil {
		t.Fatal("clearing sole Action with unnamed call must prune divInteract to nil")
	}

	d.On(h1).On(ActionHandler{}).On(h2)
	if d.interact == nil || len(d.interact.actionHandlers) != 2 ||
		d.interact.actionHandlers[0].name != "item.open" ||
		d.interact.actionHandlers[1].name != "item.open" {
		t.Fatalf("Div.On order/filtering mismatch: %+v", d.interact)
	}
}

func TestStaticFocusableDivStaysColdNil(t *testing.T) {
	t.Parallel()
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)

	pipe.runSyncFrame(Column(Div().Focusable(true)), 200, 100, 1)
	child := tree.rootNode().children[0]
	if child.cold != nil {
		t.Fatal("static Div().Focusable(true) must keep cold == nil")
	}
	if child.flags&flagFocusable == 0 {
		t.Fatal("static Div().Focusable(true) must set flagFocusable")
	}

	tree.runRoot(Column(Div().Focusable(false)), true)
	child = tree.rootNode().children[0]
	if child.cold != nil {
		t.Fatal("static Div().Focusable(false) must keep cold == nil")
	}
	if child.flags&flagFocusable != 0 {
		t.Fatal("Div().Focusable(false) must clear flagFocusable")
	}
}

func TestOnKeyDownAndOnActionTransparentWrappers(t *testing.T) {
	t.Parallel()
	var nilKD *keyDownWrapperElement
	var nilAct *actionWrapperElement
	if !nilKD.isNilElem() || nilKD.wrappedChild() != nil {
		t.Fatal("nil keyDownWrapperElement helpers mismatch")
	}
	if !nilAct.isNilElem() || nilAct.wrappedChild() != nil {
		t.Fatal("nil actionWrapperElement helpers mismatch")
	}

	// Empty slots (including wrapped empty single-slots) stay zero-allocation emptySlotSingleton.
	wrappedEmpty := &identityElement{kind: identityKey, text: "k", child: emptySlotSingleton}
	if OnKeyDown(nil, nil) != emptySlotSingleton ||
		OnKeyDown(nil, When(false, Div())) != emptySlotSingleton ||
		OnKeyDown(nil, wrappedEmpty) != emptySlotSingleton {
		t.Fatal("OnKeyDown empty child must return emptySlotSingleton")
	}
	if OnAction(ActionHandler{}, nil) != emptySlotSingleton ||
		OnAction(ActionHandler{}, When(false, Div())) != emptySlotSingleton ||
		OnAction(ActionHandler{}, wrappedEmpty) != emptySlotSingleton {
		t.Fatal("OnAction empty child must return emptySlotSingleton")
	}
	innerDiv := Div()
	if OnKeyDown(nil, innerDiv).(transparentWrapper).wrappedChild() != innerDiv {
		t.Fatal("live OnKeyDown wrapper must return inner child")
	}
	if OnAction(ActionHandler{}, innerDiv).(transparentWrapper).wrappedChild() != innerDiv {
		t.Fatal("live OnAction wrapper must return inner child")
	}

	// Invalid/nil handlers still preserve single-slot validation against multi-element children.
	for _, tc := range []struct {
		name string
		el   Element
	}{
		{name: "OnKeyDown nil handler", el: OnKeyDown(nil, Fragment(Div(), Div()))},
		{name: "OnAction invalid handler", el: OnAction(ActionHandler{}, Fragment(Div(), Div()))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tree := newTreeStore(NewApp())
			pipe := newFramePipeline(tree, nil)
			defer func() {
				r := recover()
				err, ok := r.(error)
				if !ok || !errors.Is(err, errMultiElementInSingleSlot) {
					t.Fatalf("expected errMultiElementInSingleSlot, got %v", r)
				}
			}()
			pipe.runSyncFrame(Column(tc.el), 100, 100, 1)
		})
	}

	// Nil/invalid handlers over a valid single child must not allocate nodeCold.
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(Column(
		OnKeyDown(nil, OnAction(ActionHandler{}, Div())),
	), 100, 100, 1)
	if ch := tree.rootNode().children[0]; ch.cold != nil {
		t.Fatal("nil/invalid transparent wrappers must not allocate nodeCold")
	}

	// Nested wrappers inside Column collect outer-to-inner and coexist with element handlers.
	var trace []string
	makeKD := func(label string) KeyHandler {
		return func(*Cx, KeyEvent) bool {
			trace = append(trace, label)
			return false
		}
	}
	act := NewAction("doc.edit", Mutate)
	makeAH := func(label string) ActionHandler {
		return act.Handle(func(*Cx) error {
			trace = append(trace, label)
			return nil
		})
	}
	tree.runRoot(Column(
		OnKeyDown(makeKD("kd-outer"),
			OnKeyDown(makeKD("kd-inner"),
				OnAction(makeAH("ah-outer"),
					OnAction(makeAH("ah-inner"),
						Div().OnKeyDown(makeKD("kd-elem")).On(makeAH("ah-elem")).Action(act),
					),
				),
			),
		),
	), true)

	node := tree.rootNode().children[0]
	if node.cold == nil || node.cold.interact == nil {
		t.Fatal("expected reconciled interactCold")
	}
	ic := node.cold.interact
	if len(ic.wrapKeyDowns) != 2 || len(ic.wrapActionHandlers) != 2 || len(ic.actionHandlers) != 1 || ic.onKeyDown == nil || ic.actionCall != act {
		t.Fatalf("unexpected interactCold layout: %+v", ic)
	}
	ic.wrapKeyDowns[0](nil, KeyEvent{})
	ic.wrapKeyDowns[1](nil, KeyEvent{})
	ic.onKeyDown(nil, KeyEvent{})
	_ = ic.wrapActionHandlers[0].run(nil, nil)
	_ = ic.wrapActionHandlers[1].run(nil, nil)
	_ = ic.actionHandlers[0].run(nil, nil)
	want := "kd-outer,kd-inner,kd-elem,ah-outer,ah-inner,ah-elem"
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("handler collection order = %q, want %q", got, want)
	}

	// Clearing all wrappers and element handlers drops interactCold.
	tree.runRoot(Column(Div()), true)
	if node.cold != nil && node.cold.interact != nil {
		t.Fatal("removing all key/action handlers must clear interactCold")
	}

	// Wrapper-only node without element interact keeps element slots nil.
	tree.runRoot(Column(OnKeyDown(makeKD("only-wrap"), Div())), true)
	node = tree.rootNode().children[0]
	if node.cold == nil || node.cold.interact == nil || node.cold.interact.onKeyDown != nil || len(node.cold.interact.wrapKeyDowns) != 1 {
		t.Fatalf("wrapper-only interactCold mismatch: %+v", node.cold)
	}
}

func TestKeyAndActionIncrementalVerificationAndCompareBranches(t *testing.T) {
	t.Parallel()
	sliceAct := NewActionOf[[]string]("items.select", Interact)
	anySliceAct := NewActionOf[any]("items.any", Interact)
	ptrAct := NewActionOf[*testActionPayload]("items.payload", Mutate)
	plainAct := NewAction("items.reset", Read)
	kh := func(*Cx, KeyEvent) bool { return false }

	app := NewApp()
	stepSig := NewState(0)
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	pipe.verifyIncremental = true

	rootEl := Func(func(cx *Cx) Element {
		switch stepSig.Get(cx) {
		case 0:
			// Slice, any holding []string (non-comparable dynamic type), and pointer payload.
			return Column(
				OnKeyDown(kh, Div().Focusable(true).Action(sliceAct.With([]string{"a", "b"})).On(plainAct.Handle(func(*Cx) error { return nil }))),
				OnAction(plainAct.Handle(func(*Cx) error { return nil }), Div().Action(anySliceAct.With([]string{"a"}))),
				Div().Action(ptrAct.With(&testActionPayload{ID: 7})),
			)
		case 1:
			// Distinct pointer allocation holding equal value + changed slice/handlers.
			return Column(
				Div().Focusable(false).Action(sliceAct.With([]string{"c"})),
				Div().Action(anySliceAct.With([]string{"a", "b"})),
				Div().Action(ptrAct.With(&testActionPayload{ID: 7})),
			)
		default:
			// Remove all actions and handlers.
			return Column(Div(), Div(), Div())
		}
	})

	for step := 0; step <= 2; step++ {
		if step > 0 {
			stepSig.Set(step)
		}
		pipe.runSyncFrame(rootEl, 300, 200, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("step %d oracle mismatch: %v", step, pipe.lastVerifyErr)
		}
	}

	// Direct compareNodeInteract branch checks (mismatch & nil-arg paths).
	makeNode := func(ic *interactCold) *RenderNode {
		n := &RenderNode{}
		if ic != nil {
			n.cold = &nodeCold{interact: ic}
		}
		return n
	}
	hA := plainAct.Handle(func(*Cx) error { return nil })
	hB := NewAction("items.other", Read).Handle(func(*Cx) error { return nil })
	if err := compareNodeInteract("/eq-no-call", makeNode(&interactCold{onKeyDown: kh}), makeNode(&interactCold{onKeyDown: kh})); err != nil {
		t.Fatalf("expected equal interactCold without actionCall, got %v", err)
	}
	if err := compareNodeInteract("/a", makeNode(&interactCold{onKeyDown: kh}), makeNode(&interactCold{})); err == nil {
		t.Fatal("expected onKeyDown mismatch")
	}
	if err := compareNodeInteract("/b", makeNode(&interactCold{wrapKeyDowns: []KeyHandler{kh}}), makeNode(&interactCold{})); err == nil {
		t.Fatal("expected wrapKeyDowns len mismatch")
	}
	if err := compareNodeInteract("/c", makeNode(&interactCold{actionHandlers: []ActionHandler{hA}}), makeNode(&interactCold{})); err == nil {
		t.Fatal("expected actionHandlers len mismatch")
	}
	if err := compareNodeInteract("/d", makeNode(&interactCold{actionHandlers: []ActionHandler{hA}}), makeNode(&interactCold{actionHandlers: []ActionHandler{hB}})); err == nil {
		t.Fatal("expected actionHandlers entry mismatch")
	}
	if err := compareNodeInteract("/e", makeNode(&interactCold{wrapActionHandlers: []ActionHandler{hA}}), makeNode(&interactCold{wrapActionHandlers: []ActionHandler{hB}})); err == nil {
		t.Fatal("expected wrapActionHandlers entry mismatch")
	}
	if err := compareNodeInteract("/f", makeNode(&interactCold{actionCall: plainAct}), makeNode(&interactCold{})); err == nil {
		t.Fatal("expected actionCall presence mismatch")
	}
	if err := compareNodeInteract("/g", makeNode(&interactCold{actionCall: plainAct}), makeNode(&interactCold{actionCall: NewAction("items.other", Read)})); err == nil {
		t.Fatal("expected actionCall meta mismatch")
	}
	if err := compareNodeInteract("/h", makeNode(&interactCold{actionCall: ptrAct.With(&testActionPayload{ID: 7})}), makeNode(&interactCold{actionCall: ptrAct.With(&testActionPayload{ID: 8})})); err == nil {
		t.Fatal("expected actionCall arg mismatch")
	}
	if !actionArgEqual(nil, nil) || actionArgEqual(nil, 1) || actionArgEqual(1, nil) {
		t.Fatal("actionArgEqual nil handling mismatch")
	}
	if !actionArgEqual(42, 42) || actionArgEqual(42, 43) {
		t.Fatal("actionArgEqual scalar handling mismatch")
	}
	if !actionArgEqual(math.NaN(), math.NaN()) || actionArgEqual(math.NaN(), 0.0) {
		t.Fatal("actionArgEqual NaN handling mismatch")
	}
	fnA := func() {}
	fnB := func() {}
	var nilFn func()
	if !actionArgEqual(fnA, fnB) || actionArgEqual(nilFn, fnA) || actionArgEqual(fnA, nilFn) || !actionArgEqual(nilFn, nilFn) {
		t.Fatal("actionArgEqual func() handling mismatch")
	}
	if !actionArgEqual([]int{1, 2}, []int{1, 2}) || actionArgEqual([]int{1, 2}, []int{1, 3}) {
		t.Fatal("actionArgEqual []int handling mismatch")
	}
	if !actionArgEqual(typedActionArg[any]{value: []string{"a"}}, typedActionArg[any]{value: []string{"a"}}) {
		t.Fatal("actionArgEqual non-comparable value equality failed")
	}

	// End-to-end incremental Oracle verification with func() and NaN ActionCall payloads (unlocks M2.2a RadioGroup[func()]).
	fnAct := NewActionOf[func()]("radio.select", Interact)
	nanAct := NewActionOf[float64]("slider.nan", Interact)
	stepFn := NewState(0)
	fnRoot := Func(func(cx *Cx) Element {
		switch stepFn.Get(cx) {
		case 0:
			return Column(
				Div().Action(fnAct.With(func() {})),
				Div().Action(nanAct.With(math.NaN())),
			)
		default:
			return Column(
				Div().Action(fnAct.With(func() {})),
				Div().Action(nanAct.With(math.NaN())),
			)
		}
	})
	fnTree := newTreeStore(NewApp())
	fnPipe := newFramePipeline(fnTree, nil)
	fnPipe.verifyIncremental = true
	fnPipe.runSyncFrame(fnRoot, 200, 120, 1)
	if fnPipe.lastVerifyErr != nil {
		t.Fatalf("func/NaN ActionCall initial oracle mismatch: %v", fnPipe.lastVerifyErr)
	}
	stepFn.Set(1)
	fnPipe.runSyncFrame(fnRoot, 200, 120, 1)
	if fnPipe.lastVerifyErr != nil {
		t.Fatalf("func/NaN ActionCall update oracle mismatch: %v", fnPipe.lastVerifyErr)
	}
}
