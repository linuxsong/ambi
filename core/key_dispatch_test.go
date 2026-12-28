package core

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestCanonicalizeKeyAndUnifiedFIFOQueue(t *testing.T) {
	t.Parallel()

	// canonicalizeKeyInput clears Target, masks unknown modifiers, rejects invalid keys.
	canon, ok := canonicalizeKeyInput(KeyEvent{Key: "a", Text: "a", Modifiers: ModifierShift | Modifiers(0xF0), Target: 99})
	if !ok || canon.Target != 0 || canon.Modifiers != ModifierShift || canon.Key != "a" {
		t.Fatalf("canonicalizeKeyInput valid = (%+v, %v)", canon, ok)
	}
	for _, bad := range []KeyName{"", "A", " ", "notakey"} {
		if _, ok := canonicalizeKeyInput(KeyEvent{Key: bad}); ok {
			t.Fatalf("canonicalizeKeyInput(%q) must return false", bad)
		}
	}

	// Overflow message is neutral across pointer and key inputs.
	if !strings.Contains(errPendingInputQueueOverflow.Error(), "pending inputs canceled") {
		t.Fatalf("unexpected overflow error text: %q", errPendingInputQueueOverflow.Error())
	}

	// Mixed pointer + key FIFO ordering while reentrant inside OnKeyDown.
	var order []string
	var hc *headlessCore
	root := Div().Style(NewStyle().Width(100).Height(80).Build()).
		OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			order = append(order, "key:"+string(ev.Key))
			if ev.Key == "a" {
				hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 10, Y: 10}})
				hc.win.sendKey(KeyEvent{Key: "b"})
			}
			return true
		}).
		OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerMove {
				order = append(order, "ptr:move")
			}
			return true
		})
	hc = newHeadlessCore(corebridge.HeadlessConfig{Root: root, Width: 100, Height: 80})
	defer hc.Close()
	hc.win.sendKey(KeyEvent{Key: "a"})
	if !slices.Equal(order, []string{"key:a", "ptr:move", "key:b"}) {
		t.Fatalf("mixed FIFO order = %v, want [key:a ptr:move key:b]", order)
	}

	// Hidden window drops queued keys while still consuming retained pointer releases.
	var keySeen bool
	var hcH *headlessCore
	hideDuringFlush := NewState(false)
	hideComp := Mount(func(*InitContext) *mountHookComp {
		return &mountHookComp{onMount: func(*Cx) {
			hcH.win.sendKey(KeyEvent{Key: "z"})
			hcH.win.hide()
		}}
	})
	rootH := Func(func(cx *Cx) Element {
		var child Element
		if hideDuringFlush.Get(cx) {
			child = hideComp
		}
		return Div(child).Style(NewStyle().Width(100).Height(80).Build()).
			OnKeyDown(func(*Cx, KeyEvent) bool { keySeen = true; return true })
	})
	hcH = newHeadlessCore(corebridge.HeadlessConfig{
		Root:   rootH,
		Width:  100,
		Height: 80,
	})
	defer hcH.Close()
	hcH.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	hideDuringFlush.Set(true)
	// Secondary Down triggers flushRunning without deducting the retained Primary button.
	hcH.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
	hcH.win.sendKey(KeyEvent{Key: "y"})
	if keySeen {
		t.Fatal("hidden window must drop queued and direct key events")
	}
	if !hcH.win.input.hasRetainedButtons() {
		t.Fatal("expected retained button after hide during flushRunning")
	}
	hcH.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if hcH.win.input.hasRetainedButtons() {
		t.Fatal("hidden retained release must clear retainedButtons")
	}
	if hcH.win.input.eventCxDepth != 0 {
		t.Fatalf("eventCxDepth leaked: %d", hcH.win.input.eventCxDepth)
	}

	// Key abort inside prepareDiscreteInput must NOT deduct retainedButtons for pointer sessions.
	var hcK *headlessCore
	trigger := NewState(false)
	var btnSeen bool
	hideOnKeyComp := Mount(func(*InitContext) *mountHookComp {
		return &mountHookComp{onMount: func(*Cx) {
			hcK.win.hide()
		}}
	})
	rootK := Func(func(cx *Cx) Element {
		var child Element
		if trigger.Get(cx) {
			child = hideOnKeyComp
		}
		return Div(child).Style(NewStyle().Width(80).Height(80).Build()).OnPointer(func(*Cx, PointerEvent) bool {
			btnSeen = true
			return true
		})
	})
	hcK = newHeadlessCore(corebridge.HeadlessConfig{Root: rootK, Width: 80, Height: 80})
	defer hcK.Close()
	hcK.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
	if !btnSeen {
		t.Fatal("expected pointer down delivered")
	}
	trigger.Set(true)
	hcK.win.sendKey(KeyEvent{Key: "a"})
	if !hcK.win.input.hasRetainedButtons() {
		t.Fatal("key flush abort must keep all retainedButtons intact")
	}

	// Key dispatch defers via pushFrontPendingInput when discrete flush leaves postEvents (>256 budget).
	var kOrder []string
	var hcD *headlessCore
	mountPost := NewState(false)
	postComp := Mount(func(*InitContext) *mountHookComp {
		return &mountHookComp{onMount: func(cx *Cx) {
			for i := range 257 {
				idx := i
				cx.win.pipeline.lifecycle.postEvents = append(cx.win.pipeline.lifecycle.postEvents, func() {
					switch idx {
					case 0:
						kOrder = append(kOrder, "post0")
					case 256:
						kOrder = append(kOrder, "post256")
					}
				})
			}
		}}
	})
	rootD := Func(func(cx *Cx) Element {
		var child Element
		if mountPost.Get(cx) {
			child = postComp
		}
		return Div(child).Style(NewStyle().Width(80).Height(80).Build()).OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			kOrder = append(kOrder, string(ev.Key))
			return true
		})
	})
	hcD = newHeadlessCore(corebridge.HeadlessConfig{Root: rootD, Width: 80, Height: 80})
	defer hcD.Close()
	mountPost.Set(true)
	hcD.win.sendKey(KeyEvent{Key: "k"})
	if !slices.Equal(kOrder, []string{"post0"}) {
		t.Fatalf("expected key deferred behind postEvent budget, got %v", kOrder)
	}
	hcD.Frame()
	if !slices.Equal(kOrder, []string{"post0", "post256", "k"}) {
		t.Fatalf("expected deferred key delivered after postEvents, got %v", kOrder)
	}
}

func TestKeyDispatchLayersL1ToL5AndActivate(t *testing.T) {
	t.Parallel()

	// Verify "activate" moved into early builtin keys (before app bindings).
	uses := keyUsesForBindings([]KeyBinding{Key("enter", NewAction("x", Interact))}, Keystroke{Key: KeyEnter}, "darwin", true)
	activateIdx := -1
	appIdx := -1
	for i, u := range uses {
		if u.Builtin == "activate" {
			activateIdx = i
		}
		if u.Action != nil {
			appIdx = i
		}
	}
	if activateIdx < 0 || appIdx < 0 || activateIdx >= appIdx {
		t.Fatalf("expected builtin activate before app binding, got %+v", uses)
	}

	var log []string
	btnRef := NewRef()
	bRef := NewRef()
	actSave := NewAction("btn.save", Mutate)
	var hc *headlessCore

	root := Func(func(*Cx) Element {
		return OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
			log = append(log, "parent-wrap:"+string(ev.Key))
			return false
		},
			Div(
				OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
					log = append(log, "btn-wrap-outer:"+string(ev.Key))
					return ev.Key == "w"
				},
					OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
						log = append(log, "btn-wrap-inner:"+string(ev.Key))
						return ev.Key == "i"
					},
						Div().ID("btn").Ref(btnRef).Focusable(true).
							Style(NewStyle().Width(60).Height(40).Build()).
							OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
								log = append(log, "btn-key:"+string(ev.Key))
								if ev.Key == "f" {
									cx.Focus(bRef.NodeID()) // changes pendingSeq; skips L2 & L5
								}
								return ev.Key == "s"
							}).
							OnClick(func(*Cx) {
								log = append(log, "btn-click")
							}).
							Action(actSave),
					),
				),
				Div().ID("b").Ref(bRef).Focusable(true).Style(NewStyle().Width(60).Height(40).Build()),
			).On(actSave.Handle(func(*Cx) error {
				log = append(log, "parent-save")
				return nil
			})).OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
				log = append(log, "parent-key:"+string(ev.Key))
				return false
			}).Style(NewStyle().Width(120).Height(80).Build()),
		)
	})

	hc = newHeadlessCore(corebridge.HeadlessConfig{Root: root, Width: 120, Height: 80})
	defer hc.Close()

	// Verify unfocused L3 exact bubble order after stripping transparent root host.
	log = nil
	hc.win.sendKey(KeyEvent{Key: "u"})
	if !slices.Equal(log, []string{"parent-key:u", "parent-wrap:u"}) {
		t.Fatalf("unfocused L3 bubble mismatch: %v", log)
	}

	// L5 Tab when unfocused picks first focusable stop; Shift+Tab wraps.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	if hc.win.focus.nodeID != btnRef.NodeID() || !hc.win.focus.focusVisible {
		t.Fatalf("initial Tab focus = (%d, visible=%v), want btn=%d", hc.win.focus.nodeID, hc.win.focus.focusVisible, btnRef.NodeID())
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab, Modifiers: ModifierShift, Repeat: true})
	hc.Frame()
	if hc.win.focus.nodeID != bRef.NodeID() {
		t.Fatalf("Shift+Tab repeat wrap focus = %d, want b=%d", hc.win.focus.nodeID, bRef.NodeID())
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	if hc.win.focus.nodeID != btnRef.NodeID() {
		t.Fatalf("Tab wrap back = %d, want btn=%d", hc.win.focus.nodeID, btnRef.NodeID())
	}

	// L1 ordering: onKeyDown before inner wrap before outer wrap.
	log = nil
	hc.win.sendKey(KeyEvent{Key: "s"})
	if !slices.Equal(log, []string{"btn-key:s"}) {
		t.Fatalf("L1 consumed onKeyDown log = %v", log)
	}
	log = nil
	hc.win.sendKey(KeyEvent{Key: "i"})
	if !slices.Equal(log, []string{"btn-key:i", "btn-wrap-inner:i"}) {
		t.Fatalf("L1 inner wrap log = %v", log)
	}
	log = nil
	hc.win.sendKey(KeyEvent{Key: "w"})
	if !slices.Equal(log, []string{"btn-key:w", "btn-wrap-inner:w", "btn-wrap-outer:w"}) {
		t.Fatalf("L1 outer wrap log = %v", log)
	}

	// L2 Enter/Space invokes shared activateNode (onClick + actionCall); Repeat stops before L3 without activating.
	log = nil
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	if !slices.Equal(log, []string{"btn-key:enter", "btn-wrap-inner:enter", "btn-wrap-outer:enter", "btn-click", "parent-save"}) {
		t.Fatalf("L2 Enter log = %v", log)
	}
	log = nil
	hc.win.sendKey(KeyEvent{Key: KeySpace, Repeat: true})
	if !slices.Equal(log, []string{"btn-key:space", "btn-wrap-inner:space", "btn-wrap-outer:space"}) {
		t.Fatalf("L2 Repeat must swallow before L3 without activating: %v", log)
	}
	// Non-zero modifier Shift+Enter and Shift+Space must NOT activate and must bubble to L3.
	log = nil
	hc.win.sendKey(KeyEvent{Key: KeyEnter, Modifiers: ModifierShift})
	if !slices.Equal(log, []string{"btn-key:enter", "btn-wrap-inner:enter", "btn-wrap-outer:enter", "parent-key:enter", "parent-wrap:enter"}) {
		t.Fatalf("Shift+Enter must not activate and must bubble L3: %v", log)
	}
	log = nil
	hc.win.sendKey(KeyEvent{Key: KeySpace, Modifiers: ModifierShift})
	if !slices.Equal(log, []string{"btn-key:space", "btn-wrap-inner:space", "btn-wrap-outer:space", "parent-key:space", "parent-wrap:space"}) {
		t.Fatalf("Shift+Space must not activate and must bubble L3: %v", log)
	}

	// Pointer click on action-only node runs dispatchDirect via activateNode.
	var actionOnlyRuns int
	aoAct := NewAction("ao.run", Interact)
	hcAO := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div().Action(aoAct).On(aoAct.Handle(func(*Cx) error {
			actionOnlyRuns++
			return nil
		})).Style(NewStyle().Width(80).Height(40).Build()),
		Width:  80,
		Height: 40,
	})
	defer hcAO.Close()
	hcAO.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	hcAO.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if actionOnlyRuns != 1 {
		t.Fatalf("pointer click on action-only node ran %d times, want 1", actionOnlyRuns)
	}

	// Test L1 revoke during onKeyDown stops wrapKeyDowns, and onClick revoke stops actionCall.
	var wrapAfterRevoke bool
	var hcRev *headlessCore
	hcRev = newHeadlessCore(corebridge.HeadlessConfig{
		Root: OnKeyDown(func(*Cx, KeyEvent) bool {
			wrapAfterRevoke = true
			return true
		}, Div().Focusable(true).Style(NewStyle().Width(40).Height(30).Build()).
			OnKeyDown(func(*Cx, KeyEvent) bool {
				hcRev.win.hide()
				return false
			})),
	})
	defer hcRev.Close()
	hcRev.win.requestFocusNode(hcRev.win.pipeline.tree.rootNode().id)
	hcRev.Frame()
	hcRev.win.sendKey(KeyEvent{Key: "x"})
	if wrapAfterRevoke {
		t.Fatal("revoked dispatch inside onKeyDown must not continue to wrapKeyDowns")
	}

	var actionAfterClickRevoke bool
	revAct := NewAction("rev.act", Mutate)
	var hcClickRev *headlessCore
	hcClickRev = newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div().Focusable(true).Style(NewStyle().Width(60).Height(40).Build()).
			OnClick(func(*Cx) { hcClickRev.win.hide() }).
			Action(revAct).
			On(revAct.Handle(func(*Cx) error { actionAfterClickRevoke = true; return nil })),
		Width:  60,
		Height: 40,
	})
	defer hcClickRev.Close()
	hcClickRev.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	hcClickRev.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if actionAfterClickRevoke {
		t.Fatal("revoked dispatch inside onClick must not invoke actionCall")
	}

	// L1 pendingSeq guard: cx.Focus inside KeyEnter L1 returning false skips L2 activation;
	// cx.Focus inside KeyEscape L1 returning false skips L5 blur.
	var seqClicks int
	seqARef, seqBRef := NewRef(), NewRef()
	hcSeq := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div(
			Div().Ref(seqARef).Focusable(true).Style(NewStyle().Width(40).Height(30).Build()).
				OnClick(func(*Cx) { seqClicks++ }).
				OnKeyDown(func(cx *Cx, ev KeyEvent) bool {
					if ev.Key == KeyEnter || ev.Key == KeyEscape {
						cx.Focus(seqBRef.NodeID())
						return false
					}
					return false
				}),
			Div().Ref(seqBRef).Focusable(true).Style(NewStyle().Width(40).Height(30).Build()),
		).Style(NewStyle().Width(100).Height(80).Build()),
		Width:  100,
		Height: 80,
	})
	defer hcSeq.Close()
	hcSeq.win.requestFocusNode(seqARef.NodeID())
	hcSeq.Frame()
	hcSeq.win.sendKey(KeyEvent{Key: KeyEnter})
	hcSeq.Frame()
	if seqClicks != 0 || hcSeq.win.focus.nodeID != seqBRef.NodeID() {
		t.Fatalf("KeyEnter L1 focus change must skip L2 activation: clicks=%d focus=%d want b=%d", seqClicks, hcSeq.win.focus.nodeID, seqBRef.NodeID())
	}
	hcSeq.win.requestFocusNode(seqARef.NodeID())
	hcSeq.Frame()
	hcSeq.win.sendKey(KeyEvent{Key: KeyEscape})
	hcSeq.Frame()
	if hcSeq.win.focus.nodeID != seqBRef.NodeID() {
		t.Fatalf("KeyEscape L1 focus change must skip L5 blur: focus=%d want b=%d", hcSeq.win.focus.nodeID, seqBRef.NodeID())
	}

	// Switch focus to bRef for Escape tests below.
	hc.win.requestFocusNode(bRef.NodeID())
	hc.Frame()

	// L5 Escape blurs on non-repeat, consumes repeat without extra blur.
	hc.win.sendKey(KeyEvent{Key: KeyEscape, Repeat: true})
	seqAfterRepeat := hc.win.focus.pendingSeq
	hc.Frame()
	if hc.win.focus.nodeID != bRef.NodeID() {
		t.Fatal("Escape repeat must not blur")
	}
	hc.win.sendKey(KeyEvent{Key: KeyEscape})
	if hc.win.focus.pendingSeq != seqAfterRepeat+1 {
		t.Fatal("Escape non-repeat must call requestBlur once")
	}
	hc.Frame()
	if hc.win.focus.nodeID != 0 {
		t.Fatalf("Escape must blur focus, got %d", hc.win.focus.nodeID)
	}
	// Unfocused Escape is a no-op.
	seqUnfocused := hc.win.focus.pendingSeq
	hc.win.sendKey(KeyEvent{Key: KeyEscape})
	if hc.win.focus.pendingSeq != seqUnfocused {
		t.Fatal("unfocused Escape must not mutate focus")
	}

	if hc.win.input.eventCxDepth != 0 {
		t.Fatalf("eventCxDepth leaked: %d", hc.win.input.eventCxDepth)
	}
}

func TestKeyDispatchL5ContextMenuRepeatSymmetry(t *testing.T) {
	t.Parallel()

	var events []ContextMenuEvent
	menuRef := NewRef()
	noMenuRef := NewRef()
	root := Div(
		Div().Ref(menuRef).Focusable(true).Style(NewStyle().Absolute().Left(10).Top(20).Width(50).Height(30).Build()).
			OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
				events = append(events, ev)
				return true
			}),
		Div().Ref(noMenuRef).Focusable(true).Style(NewStyle().Absolute().Left(70).Top(20).Width(50).Height(30).Build()),
	).Style(NewStyle().Width(140).Height(80).Build())
	hc := newHeadlessCore(corebridge.HeadlessConfig{Root: root, Width: 140, Height: 80})
	defer hc.Close()

	// Focused node WITH handler: non-repeat sends ContextMenuKeyboard with complete geometry; repeat consumes silently.
	hc.win.requestFocusNode(menuRef.NodeID())
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: KeyMenu})
	hc.win.sendKey(KeyEvent{Key: KeyF10, Modifiers: ModifierShift})
	wantRect := Rect{X: 10, Y: 20, Width: 50, Height: 30}
	wantCenter := wantRect.Center()
	wantLocal := Point{X: 25, Y: 15}
	if len(events) != 2 {
		t.Fatalf("expected 2 keyboard context menu events, got %+v", events)
	}
	for i, wantMod := range []Modifiers{ModifierNone, ModifierShift} {
		ev := events[i]
		if ev.Source != ContextMenuKeyboard || ev.Modifiers != wantMod || ev.AnchorNode != menuRef.NodeID() || ev.AnchorRect != wantRect || ev.Position != wantCenter || ev.LocalPosition != wantLocal {
			t.Fatalf("events[%d] mismatch: got %+v want src=kbd mod=%v anchor=%d rect=%+v pos=%+v local=%+v",
				i, ev, wantMod, menuRef.NodeID(), wantRect, wantCenter, wantLocal)
		}
	}
	// End-to-end sendKey with Repeat=true must not fire handler again.
	hc.win.sendKey(KeyEvent{Key: KeyMenu, Repeat: true})
	if len(events) != 2 {
		t.Fatalf("end-to-end repeat sendKey(KeyMenu) fired handler: %+v", events)
	}
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	gotWithHandlerRepeat := hc.win.dispatchKeyL5ContextMenu(hc.win.pipeline.tree, menuRef.NodeID(), KeyEvent{Key: KeyMenu, Repeat: true})
	hc.win.input.leaveInputDispatch()
	if !gotWithHandlerRepeat {
		t.Fatal("repeat context menu with handler must return true")
	}

	// Focused node WITHOUT handler: both non-repeat and repeat return false (symmetric, no swallowing).
	hc.win.requestFocusNode(noMenuRef.NodeID())
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: KeyMenu, Repeat: true})
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	gotNoHandler := hc.win.dispatchKeyL5ContextMenu(hc.win.pipeline.tree, noMenuRef.NodeID(), KeyEvent{Key: KeyMenu})
	gotNoHandlerRepeat := hc.win.dispatchKeyL5ContextMenu(hc.win.pipeline.tree, noMenuRef.NodeID(), KeyEvent{Key: KeyMenu, Repeat: true})
	hc.win.input.leaveInputDispatch()
	if gotNoHandler {
		t.Fatal("non-repeat context menu without handler must return false")
	}
	if gotNoHandlerRepeat {
		t.Fatal("repeat context menu without handler must return false")
	}
}

func TestKeyDispatchL4ZeroAllocAndSlowPathOverflow(t *testing.T) {
	app := NewApp()
	defer app.closeApp()
	a1 := NewAction("l4.1", Interact)
	a2 := NewAction("l4.2", Interact)
	a3 := NewAction("l4.3", Interact)
	a4 := NewAction("l4.4", Interact)
	a5 := NewAction("l4.5", Interact)
	var hits []string
	app.On(a5.Handle(func(*Cx) error {
		hits = append(hits, "a5")
		return nil
	}))
	if err := app.BindKeys(
		Key("ctrl-k", a1),
		Key("ctrl-k", a2),
		Key("ctrl-k", a3),
		Key("ctrl-k", a4),
		Key("ctrl-k", a5),
	); err != nil {
		t.Fatalf("BindKeys: %v", err)
	}
	// Mutating app.bindings inside a handler must not affect the in-flight snapshot.
	var log []string
	app.On(a1.Handle(func(*Cx) error {
		log = append(log, "a1-err")
		_ = app.SetKeyBindings()
		return ErrNoHandler{Action: "custom"}
	}))

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Root:   Div().Style(NewStyle().Width(80).Height(60).Build()),
		Width:  80,
		Height: 60,
	})
	defer hc.Close()

	// Unmatched ordinary key typing must scan all 5 bindings and still allocate 0 bytes/op on L4.
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	defer hc.win.input.leaveInputDispatch()
	if hc.win.input.dispatchRevoked() {
		t.Fatal("expected active non-revoked dispatch state before L4 alloc check")
	}
	allocs := testing.AllocsPerRun(50, func() {
		if hc.win.dispatchKeyL4Bindings(KeyEvent{Key: "x"}) {
			t.Fatal("unmatched key must not be handled")
		}
	})
	if allocs != 0 {
		t.Fatalf("L4 unmatched key allocs = %v, want 0", allocs)
	}
	hc.win.input.leaveInputDispatch()

	// Hit 5 bindings (> stack cap 4) exercises heap growth slow path; first handled error stops,
	// reports ErrNoHandler, and clearing app.bindings inside a1 leaves KeyBindings empty without affecting snapshot.
	hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
	if !slices.Equal(log, []string{"a1-err"}) || len(hits) != 0 || len(app.KeyBindings()) != 0 {
		t.Fatalf("L4 handled error should stop dispatch and clear bindings: log=%v hits=%v bindings=%d", log, hits, len(app.KeyBindings()))
	}
	// Re-enter dispatch scope only to satisfy the outer defer cleanly.
	hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
	var sawCustom bool
	for _, err := range hc.win.errLedger.entries {
		var nh ErrNoHandler
		if errors.As(err, &nh) && nh.Action == "custom" {
			sawCustom = true
		}
	}
	if !sawCustom {
		t.Fatalf("expected custom ErrNoHandler reported, got %v", hc.win.errLedger.entries)
	}

	// Fallthrough across unhandled bindings reaches a5 on the 5th slot (> cap 4).
	app2 := NewApp()
	defer app2.closeApp()
	app2.On(a5.Handle(func(*Cx) error {
		hits = append(hits, "a5-reached")
		return nil
	}))
	_ = app2.BindKeys(
		Key("ctrl-j", a1),
		Key("ctrl-j", a2),
		Key("ctrl-j", a3),
		Key("ctrl-j", a4),
		Key("ctrl-j", a5),
	)
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div().Style(NewStyle().Width(80).Height(60).Build())})
	defer hc2.Close()
	hc2.win.sendKey(KeyEvent{Key: "j", Modifiers: ModifierControl})
	if !slices.Equal(hits, []string{"a5-reached"}) {
		t.Fatalf("expected 5th binding slow path to reach a5, got %v", hits)
	}

	// Also exercise exact cap=4 slot match with fallthrough.
	app4 := NewApp()
	defer app4.closeApp()
	var hit4 bool
	app4.On(a4.Handle(func(*Cx) error {
		hit4 = true
		return nil
	}))
	_ = app4.BindKeys(
		Key("ctrl-m", a1),
		Key("ctrl-m", a2),
		Key("ctrl-m", a3),
		Key("ctrl-m", a4),
	)
	hc4 := newHeadlessCore(corebridge.HeadlessConfig{App: app4, Root: Div().Style(NewStyle().Width(80).Height(60).Build())})
	defer hc4.Close()
	hc4.win.sendKey(KeyEvent{Key: "m", Modifiers: ModifierControl})
	if !hit4 {
		t.Fatal("expected exact cap=4 binding to reach a4")
	}
}

func TestActionDispatchPrecedenceAppMetaGuardAndModalScope(t *testing.T) {
	t.Parallel()

	app := NewApp()
	defer app.closeApp()
	same := NewAction("doc.act", Mutate)
	otherMeta := NewAction("doc.act", Sensitive) // same name, distinct *actionMeta
	modalAct := NewAction("modal.ok", Interact)
	blockedAct := NewAction("outer.blocked", Interact)
	noHandlerAct := NewAction("outer.missing", Read)

	var trace []string
	app.On(same.Handle(func(cx *Cx) error {
		if cx.env != nil || cx.scope != nil {
			t.Fatal("App.On window-level Cx must have zero leaf env/scope")
		}
		trace = append(trace, "app")
		return nil
	}))

	hideModal := NewState(false)
	modalRef := NewRef()
	insideRef := NewRef()
	outerRef := NewRef()

	root := Func(func(cx *Cx) Element {
		modalStyle := NewStyle().Width(60).Height(60)
		if hideModal.Get(cx) {
			modalStyle = modalStyle.Hidden(true)
		}
		return Div(
			Div(
				Div().Ref(modalRef).Style(modalStyle.Build()).
					On(modalAct.Handle(func(*Cx) error { trace = append(trace, "modal-first"); return nil })).
					On(modalAct.Handle(func(*Cx) error { trace = append(trace, "modal-second"); return nil })).
					Child(
						Div().Ref(insideRef).Style(NewStyle().Width(40).Height(40).Build()).Action(noHandlerAct),
					),
			).Ref(outerRef).On(blockedAct.Handle(func(*Cx) error { trace = append(trace, "outer-blocked"); return nil })).
				On(noHandlerAct.Handle(func(*Cx) error { trace = append(trace, "outer-allowed-via-action"); return nil })),
		).Style(NewStyle().Width(100).Height(100).Build())
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 100, Height: 100})
	defer hc.Close()
	tStore := hc.win.pipeline.tree
	modalNode := tStore.arena.resolve(modalRef.NodeID())
	insideNode := tStore.arena.resolve(insideRef.NodeID())

	// Invalid ActionCall returns errInvalidActionCall (wrapping ErrInvalidInput).
	if err := hc.win.dispatchDirect(insideNode.id, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("dispatchDirect(nil) = %v, want ErrInvalidInput", err)
	}
	if handled, err := hc.win.dispatchIndirectInScope(insideNode.id, NewAction("", Read), nil); handled || !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("dispatchIndirectInScope(unnamed) = (%v, %v)", handled, err)
	}

	// Same-name distinct *actionMeta rejected by dispatchAppActionHandler.
	if handled, err := hc.win.dispatchAppActionHandler(otherMeta); handled || err != nil {
		t.Fatalf("dispatchAppActionHandler(otherMeta) = (%v, %v), want (false, nil)", handled, err)
	}
	if err := hc.win.dispatchDirect(insideNode.id, same); err != nil || !slices.Equal(trace, []string{"app"}) {
		t.Fatalf("dispatchDirect(same) = %v trace=%v", err, trace)
	}

	// Same-node multiple .On declarations: later wins (1c-Q5=B).
	trace = nil
	if handled, err := hc.win.dispatchIndirectInScope(outerRef.NodeID(), modalAct, modalNode); !handled || err != nil || !slices.Equal(trace, []string{"modal-second"}) {
		t.Fatalf("modal later .On wins / clamping: handled=%v err=%v trace=%v", handled, err, trace)
	}

	// Modal blocks outer action not bound inside modal.
	if handled, err := hc.win.dispatchIndirectInScope(insideNode.id, blockedAct, modalNode); handled || !errors.Is(err, errModalBlockedAction) {
		t.Fatalf("modal block = (%v, %v), want errModalBlockedAction", handled, err)
	}

	// Modal allows penetrating to outer when modal subtree binds ActionCall.
	trace = nil
	if handled, err := hc.win.dispatchIndirectInScope(insideNode.id, noHandlerAct, modalNode); !handled || err != nil || !slices.Equal(trace, []string{"outer-allowed-via-action"}) {
		t.Fatalf("modal penetrate via actionCall = (%v, %v, %v)", handled, err, trace)
	}

	// Invalid/hidden modal fails closed with errModalBlockedAction.
	hideModal.Set(true)
	hc.Frame()
	if handled, err := hc.win.dispatchIndirectInScope(insideNode.id, modalAct, modalNode); handled || !errors.Is(err, errModalBlockedAction) {
		t.Fatalf("hidden modal = (%v, %v), want errModalBlockedAction", handled, err)
	}
	hideModal.Set(false)
	hc.Frame()

	// Wrap order: inner OnAction runs before outer OnAction.
	var wrapTrace []string
	wrapAct := NewAction("wrap.act", Read)
	hcW := newHeadlessCore(corebridge.HeadlessConfig{
		Root: OnAction(wrapAct.Handle(func(*Cx) error { wrapTrace = append(wrapTrace, "outer"); return nil }),
			OnAction(wrapAct.Handle(func(*Cx) error { wrapTrace = append(wrapTrace, "inner"); return nil }),
				Div().Style(NewStyle().Width(40).Height(40).Build()),
			),
		),
	})
	defer hcW.Close()
	if err := hcW.win.dispatchDirect(hcW.win.pipeline.tree.rootNode().id, wrapAct); err != nil || !slices.Equal(wrapTrace, []string{"inner"}) {
		t.Fatalf("OnAction inner-first = (%v, %v)", err, wrapTrace)
	}

	// Closed window returns ErrNoHandler.
	hc.Close()
	if err := hc.win.dispatchDirect(insideNode.id, same); !errors.As(err, new(ErrNoHandler)) {
		t.Fatalf("closed dispatchDirect = %v, want ErrNoHandler", err)
	}
	if handled, err := hc.win.dispatchIndirectInScope(insideNode.id, same, nil); handled || !errors.As(err, new(ErrNoHandler)) {
		t.Fatalf("closed dispatchIndirectInScope = (%v, %v), want ErrNoHandler", handled, err)
	}
}

func TestD033ModalEdgeCasesAndKeyDispatchExtra(t *testing.T) {
	t.Parallel()

	// 1. D033 modal boundary cases:
	//    - sibling .On inside modal must NOT authorize penetrating to outer/App.On;
	//    - disabled/hidden .Action inside modal is pruned and blocked;
	//    - same-name distinct *actionMeta .Action inside modal is blocked;
	//    - live .Action inside modal penetrates to App.On when no outer handler exists;
	//    - live .Action inside modal with NO handler anywhere returns (false, ErrNoHandler).
	app := NewApp()
	defer app.closeApp()
	sibOnAct := NewAction("m.sibOn", Read)
	disabledAct := NewAction("m.disabled", Read)
	hiddenAct := NewAction("m.hidden", Read)
	mismatchAct1 := NewAction("m.mismatch", Read)
	mismatchAct2 := NewAction("m.mismatch", Mutate)
	appPenAct := NewAction("m.appPen", Interact)
	unhandledAct := NewAction("m.unhandled", Read)

	var trace []string
	app.On(sibOnAct.Handle(func(*Cx) error { trace = append(trace, "app-sib"); return nil }))
	app.On(appPenAct.Handle(func(*Cx) error { trace = append(trace, "app-pen"); return nil }))

	modalRef, fromRef := NewRef(), NewRef()
	root := Div(
		Div(
			Div(
				Div().Ref(fromRef).Style(NewStyle().Width(20).Height(20).Build()),
				Div().On(sibOnAct.Handle(func(*Cx) error { trace = append(trace, "sib-on"); return nil })),
				Div().Disabled(true).Action(disabledAct),
				Div().Style(NewStyle().Hidden(true).Build()).Action(hiddenAct),
				Div().Action(mismatchAct1),
				Div().Action(appPenAct),
				Div().Action(unhandledAct),
			).Ref(modalRef).Style(NewStyle().Width(80).Height(80).Build()),
		).On(disabledAct.Handle(func(*Cx) error { trace = append(trace, "outer-disabled"); return nil })).
			On(hiddenAct.Handle(func(*Cx) error { trace = append(trace, "outer-hidden"); return nil })).
			On(mismatchAct2.Handle(func(*Cx) error { trace = append(trace, "outer-mismatch"); return nil })),
	).Style(NewStyle().Width(100).Height(100).Build())

	hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 100, Height: 100})
	defer hc.Close()
	modal := hc.win.pipeline.tree.arena.resolve(modalRef.NodeID())
	fromID := fromRef.NodeID()

	for _, tc := range []struct {
		name string
		call ActionCall
	}{
		{"sibling_On_blocked", sibOnAct},
		{"disabled_Action_pruned", disabledAct},
		{"hidden_Action_pruned", hiddenAct},
		{"distinct_meta_Action_blocked", mismatchAct2},
	} {
		trace = nil
		if handled, err := hc.win.dispatchIndirectInScope(fromID, tc.call, modal); handled || !errors.Is(err, errModalBlockedAction) || len(trace) != 0 {
			t.Fatalf("%s: got (%v, %v, trace=%v), want (false, errModalBlockedAction, [])", tc.name, handled, err, trace)
		}
	}
	trace = nil
	if handled, err := hc.win.dispatchIndirectInScope(fromID, appPenAct, modal); !handled || err != nil || !slices.Equal(trace, []string{"app-pen"}) {
		t.Fatalf("modal penetrate to App.On: got (%v, %v, %v)", handled, err, trace)
	}
	if handled, err := hc.win.dispatchIndirectInScope(fromID, unhandledAct, modal); handled || !errors.As(err, new(ErrNoHandler)) {
		t.Fatalf("modal live Action with no handler: got (%v, %v), want (false, ErrNoHandler)", handled, err)
	}

	// 2. L4 hits focused node .On, unfocused transparent-root .On, and node .On beats transparent OnAction.
	appL4 := NewApp()
	defer appL4.closeApp()
	focAct := NewAction("l4.focus", Interact)
	rootAct := NewAction("l4.root", Interact)
	_ = appL4.BindKeys(Key("ctrl-f", focAct), Key("ctrl-r", rootAct))
	var l4Trace []string
	fRef := NewRef()
	hcL4 := newHeadlessCore(corebridge.HeadlessConfig{
		App: appL4,
		Root: Func(func(*Cx) Element {
			return OnAction(rootAct.Handle(func(*Cx) error { l4Trace = append(l4Trace, "root-wrap"); return nil }),
				Div(
					OnAction(focAct.Handle(func(*Cx) error { l4Trace = append(l4Trace, "focus-wrap"); return nil }),
						Div().Ref(fRef).Focusable(true).
							On(focAct.Handle(func(*Cx) error { l4Trace = append(l4Trace, "focus-node"); return nil })).
							Style(NewStyle().Width(40).Height(30).Build()),
					),
				).On(rootAct.Handle(func(*Cx) error { l4Trace = append(l4Trace, "root-node"); return nil })).
					Style(NewStyle().Width(80).Height(60).Build()),
			)
		}),
		Width:  80,
		Height: 60,
	})
	defer hcL4.Close()
	hcL4.win.sendKey(KeyEvent{Key: "r", Modifiers: ModifierControl})
	if !slices.Equal(l4Trace, []string{"root-node"}) {
		t.Fatalf("unfocused L4 transparent root .On beats OnAction: %v", l4Trace)
	}
	l4Trace = nil
	hcL4.win.requestFocusNode(fRef.NodeID())
	hcL4.Frame()
	hcL4.win.sendKey(KeyEvent{Key: "f", Modifiers: ModifierControl})
	if !slices.Equal(l4Trace, []string{"focus-node"}) {
		t.Fatalf("focused L4 node .On beats OnAction: %v", l4Trace)
	}

	// 3. Reentrant sendKey inside OnKeyDown followed by panic wakes pending work and preserves eventCxDepth == 0.
	wakes := 0
	var hcP *headlessCore
	hcP = newHeadlessCore(corebridge.HeadlessConfig{
		Root: Div().Style(NewStyle().Width(60).Height(40).Build()).
			OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
				if ev.Key == "p" {
					hcP.win.sendKey(KeyEvent{Key: "q"})
					panic("key-boom")
				}
				return true
			}),
		ManualClock: true,
	})
	defer hcP.Close()
	hcP.win.setOnNeedsFrame(func() { wakes++ })
	wakes = 0
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hcP.win.sendKey(KeyEvent{Key: "p"})
	}()
	if !panicked || wakes == 0 || !hcP.win.input.hasPendingInputs() || hcP.win.input.eventCxDepth != 0 {
		t.Fatalf("panic after reentrant sendKey: panicked=%v wakes=%d pending=%v depth=%d",
			panicked, wakes, hcP.win.input.hasPendingInputs(), hcP.win.input.eventCxDepth)
	}
	// Manual clock must remain at Unix epoch across SendKey + Settle.
	hcP.Settle()
	if got := hcP.win.pipeline.now; !got.Equal(time.Unix(0, 0).UTC()) {
		t.Fatalf("SendKey+Settle advanced manual clock to %v", got)
	}
}

func TestDivBlockActivationAndFormToggleEnter(t *testing.T) {
	t.Parallel()

	t.Run("pointer_block_retire_context_menu_and_busy_badge_passthrough", func(t *testing.T) {
		t.Parallel()
		blocked := NewState(true)
		cardClicks := 0
		btnClicks := 0
		btnCtxMenus := 0
		btnRef := NewRef()
		roCbClicks := 0
		checkedRadioClicks := 0

		activeStyle := NewStyle().Width(60).Height(30).Active(NewStyle().Background(RGB(0xaa2222)).Build()).Build()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               240,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				blk := blocked.Get(cx)
				return Column(
					// 1. BlockActivation stops click & :active while preserving focus and right-click context menu.
					Div().ID("blk-btn").Ref(btnRef).Focusable(true).BlockActivation(blk).Style(activeStyle).
						OnClick(func(*Cx) { btnClicks++ }).
						OnContextMenu(func(*Cx, ContextMenuEvent) bool { btnCtxMenus++; return true }),
					// 2. Card with non-interactive RoleStatus+Busy badges (both plain and with active-style)
					// MUST NOT block parent card clicks.
					Div().ID("card").Style(NewStyle().Width(200).Height(50).Build()).OnClick(func(*Cx) { cardClicks++ }).Child(
						Row(
							WithSemantics(NewSemantics().Role(RoleStatus).Busy(true).Build(),
								Div().ID("busy-plain").Style(NewStyle().Width(60).Height(40).Build())),
							WithSemantics(NewSemantics().Role(RoleStatus).Busy(true).Build(),
								Div().ID("busy-active-style").Style(activeStyle)),
						),
					),
					// 3. ReadOnly toggle and Checked RoleRadio block pointer clicks.
					WithSemantics(NewSemantics().Role(RoleCheckbox).ReadOnly(true).Build(),
						Div().ID("ro-cb").Style(activeStyle).OnClick(func(*Cx) { roCbClicks++ })),
					WithSemantics(NewSemantics().Role(RoleRadio).Checked(TriStateTrue).Build(),
						Div().ID("checked-radio").Style(activeStyle).OnClick(func(*Cx) { checkedRadioClicks++ })),
				)
			}),
		})
		defer hc.Close()

		clickAt := func(x, y float32) {
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: x, Y: y}})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: x, Y: y}})
			hc.Frame()
		}

		// Blocked button: pointer down sets no :active, click does not fire, focus and context menu still work.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 15, Y: 15}})
		hc.Frame()
		btnNode := hc.win.pipeline.tree.arena.resolve(btnRef.NodeID())
		if btnNode.flags&flagHasActive != 0 {
			t.Fatal("BlockActivation(true) must prevent flagHasActive on press")
		}
		if btnNode.flags&flagHasFocus == 0 {
			t.Fatal("BlockActivation(true) must still allow pointer focus")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 15, Y: 15}})
		hc.Frame()
		if btnClicks != 0 {
			t.Fatalf("blocked button fired click: %d", btnClicks)
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonSecondary, Buttons: PointerButtonsSecondary, Position: Point{X: 15, Y: 15}})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonSecondary, Position: Point{X: 15, Y: 15}})
		hc.Frame()
		if btnCtxMenus != 1 {
			t.Fatalf("BlockActivation(true) must preserve context menu: got %d, want 1", btnCtxMenus)
		}

		// Press while unblocked, then switch BlockActivation(true) mid-press -> retireSessionPresses clears :active.
		blocked.Set(false)
		hc.Frame()
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 15, Y: 15}})
		hc.Frame()
		if btnNode.flags&flagHasActive == 0 {
			t.Fatal("unblocked button expected flagHasActive on press")
		}
		blocked.Set(true)
		hc.Frame()
		if btnNode.flags&flagHasActive != 0 {
			t.Fatal("mid-press BlockActivation(true) must retire active flag on commit")
		}
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 15, Y: 15}})
		hc.Frame()
		if btnClicks != 0 {
			t.Fatalf("retired press unexpectedly clicked: %d", btnClicks)
		}

		// Clicking both plain and active-style RoleStatus+Busy badges passes through to parent card!
		clickAt(20, 45) // busy-plain inside card
		clickAt(80, 45) // busy-active-style inside card
		if cardClicks != 2 {
			t.Fatalf("RoleStatus+Busy badges blocked parent card click: cardClicks=%d, want 2", cardClicks)
		}

		// ReadOnly checkbox and checked RoleRadio block clicks.
		clickAt(15, 95)
		clickAt(15, 125)
		if roCbClicks != 0 || checkedRadioClicks != 0 {
			t.Fatalf("ro-cb=%d checked-radio=%d, want 0/0", roCbClicks, checkedRadioClicks)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("keyboard_L2_form_toggle_Enter_bubbles_while_Space_toggles_and_menuitem_accepts_both", func(t *testing.T) {
		t.Parallel()
		formEnterHits := 0
		cbAct := 0
		swAct := 0
		radAct := 0
		miCbAct := 0
		miRadAct := 0
		busyNonActEnter := 0

		cbRef := NewRef()
		swRef := NewRef()
		radRef := NewRef()
		miCbRef := NewRef()
		miRadRef := NewRef()
		busyOnlyRef := NewRef()
		blkNoClickRef := NewRef()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 240,
			Root: Column(
				WithSemantics(NewSemantics().Role(RoleCheckbox).Build(),
					Div().Ref(cbRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnClick(func(*Cx) { cbAct++ })),
				WithSemantics(NewSemantics().Role(RoleSwitch).Build(),
					Div().Ref(swRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnClick(func(*Cx) { swAct++ })),
				WithSemantics(NewSemantics().Role(RoleRadio).Checked(TriStateFalse).Build(),
					Div().Ref(radRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnClick(func(*Cx) { radAct++ })),
				WithSemantics(NewSemantics().Role(RoleMenuItemCheckbox).Build(),
					Div().Ref(miCbRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnClick(func(*Cx) { miCbAct++ })),
				WithSemantics(NewSemantics().Role(RoleMenuItemRadio).Build(),
					Div().Ref(miRadRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnClick(func(*Cx) { miRadAct++ })),
				WithSemantics(NewSemantics().Role(RoleStatus).Busy(true).Build(),
					Div().Ref(busyOnlyRef).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
						if ev.Key == KeyEnter {
							busyNonActEnter++
						}
						return false
					})),
				Div().Ref(blkNoClickRef).Focusable(true).BlockActivation(true).Style(NewStyle().Width(20).Height(20).Build()),
			).OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
				if ev.Key == KeyEnter {
					formEnterHits++
					return true
				}
				return false
			}),
		})
		defer hc.Close()

		focusAndKey := func(ref *Ref, key KeyName) {
			hc.win.requestFocusRef(ref)
			hc.Frame()
			hc.win.sendKey(KeyEvent{Key: key})
			hc.Frame()
		}

		// Form toggles: Enter bubbles to Form, Space toggles.
		for _, tc := range []struct {
			name  string
			ref   *Ref
			count *int
		}{
			{"checkbox", cbRef, &cbAct},
			{"switch", swRef, &swAct},
			{"radio", radRef, &radAct},
		} {
			beforeForm := formEnterHits
			focusAndKey(tc.ref, KeyEnter)
			if *tc.count != 0 || formEnterHits != beforeForm+1 {
				t.Fatalf("%s Enter must bubble to Form: act=%d form=%d", tc.name, *tc.count, formEnterHits)
			}
			focusAndKey(tc.ref, KeySpace)
			if *tc.count != 1 {
				t.Fatalf("%s Space must toggle via L2: act=%d", tc.name, *tc.count)
			}
		}

		// Menu item toggles: BOTH Enter and Space activate via L2 (Enter does NOT bubble to Form).
		beforeMenuForm := formEnterHits
		focusAndKey(miCbRef, KeyEnter)
		focusAndKey(miCbRef, KeySpace)
		focusAndKey(miRadRef, KeyEnter)
		focusAndKey(miRadRef, KeySpace)
		if miCbAct != 2 || miRadAct != 2 || formEnterHits != beforeMenuForm {
			t.Fatalf("menuitem toggles failed: miCb=%d miRad=%d form=%d", miCbAct, miRadAct, formEnterHits)
		}

		// Non-activatable Busy focusable node does NOT swallow Enter (bubbles to Form).
		beforeBusyForm := formEnterHits
		focusAndKey(busyOnlyRef, KeyEnter)
		if busyNonActEnter != 1 || formEnterHits != beforeBusyForm+1 {
			t.Fatalf("non-activatable Busy node swallowed Enter: busyKey=%d form=%d", busyNonActEnter, formEnterHits)
		}

		// Explicit BlockActivation(true) even without onClick consumes Enter in L2.
		beforeBlkForm := formEnterHits
		focusAndKey(blkNoClickRef, KeyEnter)
		if formEnterHits != beforeBlkForm {
			t.Fatalf("explicit BlockActivation(true) leaked Enter to Form: %d -> %d", beforeBlkForm, formEnterHits)
		}
	})
}
