package core

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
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
					// 3. Pure semantic ReadOnly toggle allows physical clicks (D4664 #Y2),
					// while checked RoleRadio still blocks pointer clicks.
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

		// Pure semantic ReadOnly checkbox allows physical clicks (D4664 #Y2); checked RoleRadio blocks clicks.
		clickAt(15, 95)
		clickAt(15, 125)
		if roCbClicks != 1 || checkedRadioClicks != 0 {
			t.Fatalf("ro-cb=%d checked-radio=%d, want 1/0", roCbClicks, checkedRadioClicks)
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

func TestCxDispatchAndRefActivate(t *testing.T) {
	t.Parallel()

	t.Run("nil_zero_winOnly_phase_guard_modal_passthrough_and_observer_nodeID", func(t *testing.T) {
		t.Parallel()
		actNode := NewAction("doc.local", Mutate)
		actApp := NewAction("doc.app", Mutate)

		// nil *Cx returns errInvalidActionCall without panicking.
		var nilCx *Cx
		if err := nilCx.Dispatch(actNode); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("nil Cx.Dispatch err = %v, want ErrInvalidInput", err)
		}
		// Zero &Cx{} returns errInvalidActionCall for invalid call and context.Canceled for valid call.
		if err := (&Cx{}).Dispatch(nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("zero Cx.Dispatch(nil) err = %v, want ErrInvalidInput", err)
		}
		if err := (&Cx{}).Dispatch(actNode); !errors.Is(err, context.Canceled) {
			t.Fatalf("zero Cx.Dispatch(valid) err = %v, want context.Canceled", err)
		}

		app := NewApp()
		var onErrs []error
		app.OnError(func(err error) { onErrs = append(onErrs, err) })

		localHits := 0
		appHits := 0
		obsHits := 0
		showModal := NewState(true)
		app.On(actApp.Handle(func(*Cx) error {
			appHits++
			return nil
		}))

		btnRef := NewRef()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 140,
			Root: Func(func(cx *Cx) Element {
				// Build / VerifyReadOnly phase guard (both cx and winOnlyCx on live windowed frames).
				if pv := callRecover(func() { _ = cx.Dispatch(actNode) }); pv == nil {
					t.Error("Cx.Dispatch during Build/VerifyReadOnly must panic")
				}
				if cx.win != nil {
					winOnly := &Cx{win: cx.win}
					if pv := callRecover(func() { _ = winOnly.Dispatch(actNode) }); pv == nil {
						t.Error("winOnlyCx.Dispatch during Build must panic")
					}
				}
				var modalContent func(*Cx) Element
				if showModal.Get(cx) {
					modalContent = func(*Cx) Element {
						return Div().ID("modal").Style(NewStyle().Width(60).Height(40).Build())
					}
				}
				return Column(
					OnAction(actNode.Handle(func(*Cx) error {
						localHits++
						return nil
					}), Div().ID("obs-box").Ref(btnRef).Style(NewStyle().Width(80).Height(40).Build()).
						OnSizeChange(func(ocx *Cx, _ Size) {
							// observer.go:627 sets nodeID -> hits enclosing OnAction(actNode)!
							if err := ocx.Dispatch(actNode); err != nil {
								t.Errorf("observer Cx.Dispatch err = %v", err)
							}
							obsHits++
						})),
					Overlay(OverlaySpec{Modal: true, Content: modalContent}),
				)
			}),
		})
		defer hc.Close()

		// Observer callback dispatched actNode from its own nodeID even while Modal is active (D033 no modal truncation!).
		if obsHits != 1 || localHits != 1 {
			t.Fatalf("observer Cx.Dispatch under Modal: obsHits=%d localHits=%d, want 1/1", obsHits, localHits)
		}

		// winOnlyCx with nil cx.app falls back to cx.win.app and dispatches across Modal cleanly.
		winOnly := &Cx{win: hc.win, nodeID: btnRef.NodeID()}
		if err := winOnly.Dispatch(actNode); err != nil || localHits != 2 {
			t.Fatalf("winOnlyCx.Dispatch(actNode) err=%v localHits=%d, want nil/2", err, localHits)
		}
		// Dead/zero nodeID falls back to keyActionOriginID -> reaches app handler.
		if err := (&Cx{app: app, win: hc.win}).Dispatch(actApp); err != nil || appHits != 1 {
			t.Fatalf("fallback Cx.Dispatch(actApp) err=%v appHits=%d, want nil/1", err, appHits)
		}
		if len(onErrs) != 0 {
			t.Fatalf("unexpected OnError entries: %v", onErrs)
		}

		// L4 binding with no handler or blocked by modal must NOT report OnError or Headless.Errors.
		unboundAct := NewAction("doc.unbound", Mutate)
		_ = app.BindKeys(Key("ctrl-k", unboundAct), Key("ctrl-m", actNode))
		hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
		hc.win.sendKey(KeyEvent{Key: "m", Modifiers: ModifierControl})
		hc.Frame()
		if localHits != 2 {
			t.Fatalf("modal-blocked L4 binding unexpectedly invoked outer handler: localHits=%d, want 2", localHits)
		}
		if len(onErrs) != 0 || len(hc.Errors()) != 0 {
			t.Fatalf("L4 unhandled/modal-blocked binding reported errors: onErrs=%v headless=%v", onErrs, hc.Errors())
		}
	})

	t.Run("d4666_cx_dispatch_direct_return_no_reporting", func(t *testing.T) {
		t.Parallel()
		persistErr := errors.New("persist-failed")
		innerFailErr := errors.New("inner-fail")

		actInnerFail := NewAction("d4666.innerFail", Mutate)
		actInnerInvalid := NewAction("d4666.innerInvalid", Mutate)
		actCancel := NewAction("d4666.cancel", Mutate)
		actOuter := NewActionOf[func(*Cx) error]("d4666.outer", Mutate)
		actUnbound := NewAction("d4666.unbound", Mutate)
		actSelfClose := NewAction("d4666.selfClose", Mutate)

		app := NewApp()
		defer app.closeApp()
		var onErrs []error
		app.OnError(func(err error) { onErrs = append(onErrs, err) })

		app.On(actInnerFail.Handle(func(*Cx) error { return innerFailErr }))
		app.On(actInnerInvalid.Handle(func(*Cx) error { return fmt.Errorf("bad arg: %w", ErrInvalidInput) }))
		app.On(actCancel.Handle(func(*Cx) error { return context.Canceled }))
		app.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  120,
			Height: 80,
			Root:   Div().Style(NewStyle().Width(60).Height(30).Build()),
		})
		defer hc.Close()

		hcClosed := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 60, Root: Div()})
		hcClosed.Close()

		hcSelfClose := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 60, Root: Div()})
		app.On(actSelfClose.Handle(func(*Cx) error {
			hcSelfClose.Close()
			return persistErr
		}))

		liveCx := &Cx{app: app, win: hc.win}
		cases := []struct {
			name          string
			call          func() error
			wantIs        error
			wantNoHandler string
			wantSubstr    string
		}{
			{
				name:   "nil_call",
				call:   func() error { return liveCx.Dispatch(nil) },
				wantIs: ErrInvalidInput,
			},
			{
				name:   "unnamed_call",
				call:   func() error { return liveCx.Dispatch(NewAction("", Mutate)) },
				wantIs: ErrInvalidInput,
			},
			{
				name:   "windowless_cx",
				call:   func() error { return (&Cx{app: app}).Dispatch(actInnerFail) },
				wantIs: context.Canceled,
			},
			{
				name:   "closed_window",
				call:   func() error { return (&Cx{app: app, win: hcClosed.win}).Dispatch(actInnerFail) },
				wantIs: context.Canceled,
			},
			{
				name: "revoked_dispatch",
				call: func() error {
					hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
					hc.win.hide()
					hc.win.show()
					defer hc.win.finishInputDispatch(true)
					return liveCx.Dispatch(actInnerFail)
				},
				wantIs: context.Canceled,
			},
			{
				name:          "no_handler",
				call:          func() error { return liveCx.Dispatch(actUnbound) },
				wantNoHandler: actUnbound.Name(),
			},
			{
				name:   "handler_business_err",
				call:   func() error { return liveCx.Dispatch(actInnerFail) },
				wantIs: innerFailErr,
			},
			{
				name:   "handler_context_canceled",
				call:   func() error { return liveCx.Dispatch(actCancel) },
				wantIs: context.Canceled,
			},
			{
				name:   "handler_invalid_input",
				call:   func() error { return liveCx.Dispatch(actInnerInvalid) },
				wantIs: ErrInvalidInput,
			},
			{
				name: "nested_wrapped_error_preserved",
				call: func() error {
					return liveCx.Dispatch(actOuter.With(func(c *Cx) error {
						return fmt.Errorf("outer-context: %w", c.Dispatch(actInnerFail))
					}))
				},
				wantIs:     innerFailErr,
				wantSubstr: "outer-context:",
			},
			{
				name:   "handler_self_close_window_returns_error_without_reporting",
				call:   func() error { return (&Cx{app: app, win: hcSelfClose.win}).Dispatch(actSelfClose) },
				wantIs: persistErr,
			},
		}

		for _, tc := range cases {
			onErrs = nil
			hc.win.errLedger.reset()
			app.errLedger.reset()
			err := tc.call()
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Fatalf("%s: err = %v, want errors.Is(%v)", tc.name, err, tc.wantIs)
			}
			if tc.wantNoHandler != "" {
				var nh ErrNoHandler
				if !errors.As(err, &nh) || nh.Action != tc.wantNoHandler {
					t.Fatalf("%s: err = %v, want ErrNoHandler(%q)", tc.name, err, tc.wantNoHandler)
				}
			}
			if tc.wantSubstr != "" && !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.wantSubstr)
			}
			if len(onErrs) != 0 || len(hc.Errors()) != 0 || len(app.errLedger.entries) != 0 {
				t.Fatalf("%s: Cx.Dispatch must not report errors: onErrs=%v headless=%v appLedger=%v",
					tc.name, onErrs, hc.Errors(), app.errLedger.entries)
			}
		}
	})

	t.Run("d4666_void_entries_single_report_swallow_self_close_and_invalid_input", func(t *testing.T) {
		t.Parallel()
		innerFailErr := errors.New("void-inner-fail")
		persistErr := errors.New("void-persist-fail")

		actInner := NewAction("d4666.void.inner", Mutate)
		actEntry := NewAction("d4666.void.entry", Mutate)

		type voidTrigger struct {
			name    string
			trigger func(hc *headlessCore, btnRef *Ref)
		}
		triggers := []voidTrigger{
			{
				name: "L4_keybinding",
				trigger: func(hc *headlessCore, _ *Ref) {
					hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
				},
			},
			{
				name: "L2_enter",
				trigger: func(hc *headlessCore, btnRef *Ref) {
					hc.win.requestFocusRef(btnRef)
					hc.Frame()
					hc.win.sendKey(KeyEvent{Key: KeyEnter})
				},
			},
			{
				name: "pointer_click",
				trigger: func(hc *headlessCore, btnRef *Ref) {
					n := hc.win.pipeline.tree.arena.resolve(btnRef.NodeID())
					pt := Point{X: n.bounds.X + n.bounds.Width/2, Y: n.bounds.Y + n.bounds.Height/2}
					hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt})
					hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: pt})
				},
			},
			{
				name: "Ref_Activate",
				trigger: func(hc *headlessCore, btnRef *Ref) {
					btnRef.Activate(&Cx{app: hc.win.app, win: hc.win})
				},
			},
		}

		// 1. Nested Cx.Dispatch wrapped with outer context reports exactly once with full outer context;
		//    swallowing the inner error and returning nil reports 0 errors.
		for _, trig := range triggers {
			t.Run("wrap_and_swallow_"+trig.name, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				defer app.closeApp()
				var onErrs []error
				app.OnError(func(err error) { onErrs = append(onErrs, err) })
				app.On(actInner.Handle(func(*Cx) error { return innerFailErr }))
				if err := app.BindKeys(Key("ctrl-k", actEntry)); err != nil {
					t.Fatalf("BindKeys: %v", err)
				}

				var mode string
				var sawInnerErr error
				app.On(actEntry.Handle(func(c *Cx) error {
					sawInnerErr = c.Dispatch(actInner)
					if mode == "swallow" {
						return nil
					}
					return fmt.Errorf("outer(%s): %w", trig.name, sawInnerErr)
				}))

				btnRef := NewRef()
				hc := newTestHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  120,
					Height: 80,
					Root:   Div().Ref(btnRef).Focusable(true).Action(actEntry).Style(NewStyle().Width(60).Height(30).Build()),
				})
				defer hc.Close()

				// Wrapped error: reported once with outer context intact.
				mode = "wrap"
				trig.trigger(hc, btnRef)
				if !errors.Is(sawInnerErr, innerFailErr) {
					t.Fatalf("inner Dispatch err = %v, want %v", sawInnerErr, innerFailErr)
				}
				if len(onErrs) != 1 || !errors.Is(onErrs[0], innerFailErr) || !strings.Contains(onErrs[0].Error(), "outer("+trig.name+")") {
					t.Fatalf("OnError = %v, want 1 outer-wrapped error", onErrs)
				}
				hErrs := hc.Errors()
				if len(hErrs) != 1 || !errors.Is(hErrs[0], innerFailErr) || !strings.Contains(hErrs[0].Error(), "outer("+trig.name+")") {
					t.Fatalf("Headless.Errors() = %v, want 1 outer-wrapped error", hErrs)
				}

				// Swallowed error: 0 reports.
				onErrs = nil
				hc.win.errLedger.reset()
				app.errLedger.reset()
				sawInnerErr = nil
				mode = "swallow"
				trig.trigger(hc, btnRef)
				if !errors.Is(sawInnerErr, innerFailErr) {
					t.Fatalf("swallow path inner Dispatch err = %v, want %v", sawInnerErr, innerFailErr)
				}
				if len(onErrs) != 0 || len(hc.Errors()) != 0 {
					t.Fatalf("swallowed error must report 0, got onErrs=%v headless=%v", onErrs, hc.Errors())
				}
			})
		}

		// 2. Void entry handler self-closes its window and returns a business error ->
		//    falls back to app.recordAppError (triggers App.OnError and visible in surviving window's Headless.Errors()).
		for _, trig := range triggers {
			t.Run("self_close_window_"+trig.name, func(t *testing.T) {
				t.Parallel()
				app := NewApp()
				defer app.closeApp()
				var onErrs []error
				app.OnError(func(err error) { onErrs = append(onErrs, err) })
				if err := app.BindKeys(Key("ctrl-k", actEntry)); err != nil {
					t.Fatalf("BindKeys: %v", err)
				}

				btnRef := NewRef()
				var hcTarget *headlessCore
				app.On(actEntry.Handle(func(*Cx) error {
					hcTarget.Close()
					return persistErr
				}))

				hcTarget = newTestHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  120,
					Height: 80,
					Root:   Div().Ref(btnRef).Focusable(true).Action(actEntry).Style(NewStyle().Width(60).Height(30).Build()),
				})
				hcSurviving := newTestHeadless(t, corebridge.HeadlessConfig{
					App:    app,
					Width:  80,
					Height: 60,
					Root:   Div(),
				})
				defer hcSurviving.Close()

				trig.trigger(hcTarget, btnRef)
				if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
					t.Fatalf("self-close OnError = %v, want [persistErr]", onErrs)
				}
				survErrs := hcSurviving.Errors()
				if len(survErrs) != 1 || !errors.Is(survErrs[0], persistErr) {
					t.Fatalf("surviving Headless.Errors() = %v, want [persistErr]", survErrs)
				}
				if len(hcTarget.Errors()) != 0 {
					t.Fatalf("closed target Headless.Errors() snapshot = %v, want empty", hcTarget.Errors())
				}
			})
		}

		// 3. Void entry handler closes the App itself -> 0 OnError, 0 ledger, 0 panic.
		t.Run("self_close_app_no_report_no_panic", func(t *testing.T) {
			t.Parallel()
			app := NewApp()
			var onErrs []error
			app.OnError(func(err error) { onErrs = append(onErrs, err) })
			if err := app.BindKeys(Key("ctrl-k", actEntry)); err != nil {
				t.Fatalf("BindKeys: %v", err)
			}
			app.On(actEntry.Handle(func(*Cx) error {
				app.closeApp()
				return persistErr
			}))
			btnRef := NewRef()
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				App:    app,
				Width:  120,
				Height: 80,
				Root:   Div().Ref(btnRef).Focusable(true).Action(actEntry).Style(NewStyle().Width(60).Height(30).Build()),
			})
			defer hc.Close()

			hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
			if len(onErrs) != 0 || len(app.errLedger.entries) != 0 {
				t.Fatalf("closed App reported errors: onErrs=%v ledger=%v", onErrs, app.errLedger.entries)
			}
		})

		// 4. D031 ErrInvalidInput and errors.Join(ErrInvalidInput, persistErr):
		//    recorded intact in errLedger / Headless.Errors() with 0 OnError (no error-tree pruning).
		t.Run("d031_invalid_input_and_joined_error", func(t *testing.T) {
			t.Parallel()
			invalidCases := []struct {
				name      string
				makeErr   func() error
				wantOther error
			}{
				{
					name:    "wrapped_invalid_input",
					makeErr: func() error { return fmt.Errorf("bad input: %w", ErrInvalidInput) },
				},
				{
					name:      "joined_invalid_and_persist",
					makeErr:   func() error { return errors.Join(fmt.Errorf("bad input: %w", ErrInvalidInput), persistErr) },
					wantOther: persistErr,
				},
			}
			for _, tc := range invalidCases {
				app := NewApp()
				var onErrs []error
				app.OnError(func(err error) { onErrs = append(onErrs, err) })
				if err := app.BindKeys(Key("ctrl-k", actEntry)); err != nil {
					t.Fatalf("BindKeys: %v", err)
				}
				var closeSelf bool
				var hcTarget *headlessCore
				app.On(actEntry.Handle(func(*Cx) error {
					if closeSelf {
						hcTarget.Close()
					}
					return tc.makeErr()
				}))
				hcTarget = newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 100, Height: 80, Root: Div()})
				hcSurviving := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 60, Root: Div()})

				// Open window path -> window ledger records intact error, 0 OnError.
				hcTarget.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
				hErrs := hcTarget.Errors()
				if len(onErrs) != 0 || len(hErrs) != 1 || !errors.Is(hErrs[0], ErrInvalidInput) {
					t.Fatalf("%s open-window: onErrs=%v headless=%v", tc.name, onErrs, hErrs)
				}
				if tc.wantOther != nil && !errors.Is(hErrs[0], tc.wantOther) {
					t.Fatalf("%s open-window joined error lost sibling: %v", tc.name, hErrs[0])
				}

				// Self-close window path -> app ledger records intact error, visible via surviving window, 0 OnError.
				closeSelf = true
				hcTarget.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
				sErrs := hcSurviving.Errors()
				if len(onErrs) != 0 || len(sErrs) != 1 || !errors.Is(sErrs[0], ErrInvalidInput) {
					t.Fatalf("%s self-close: onErrs=%v surviving=%v", tc.name, onErrs, sErrs)
				}
				if tc.wantOther != nil && !errors.Is(sErrs[0], tc.wantOther) {
					t.Fatalf("%s self-close joined error lost sibling: %v", tc.name, sErrs[0])
				}
				hcSurviving.Close()
				app.closeApp()
			}
		})

		// 5. White-box boundary guards for reportActionError (nil window, nil error, closed window with nil app).
		t.Run("reportActionError_guards", func(t *testing.T) {
			t.Parallel()
			var nilWin *Window
			nilWin.reportActionError(persistErr)
			(&Window{}).reportActionError(nil)
			(&Window{closed: true}).reportActionError(persistErr)
		})
	})

	t.Run("Ref_Activate_full_matrix", func(t *testing.T) {
		t.Parallel()
		actFire := NewAction("ref.fire", Mutate)
		app := NewApp()
		clickHits := 0
		actionHits := 0
		app.On(actFire.Handle(func(*Cx) error {
			actionHits++
			return nil
		}))

		okRef := NewRef()
		blkRef := NewRef()
		exRef := NewRef()
		dynRef := NewRef()
		unboundRef := NewRef()
		otherWinRef := NewRef()
		excludeDyn := NewState(false)
		var dynOnClickHook func(*Cx)

		hc1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				// Build / VerifyReadOnly phase guard (both cx and winOnlyCx on live windowed frames).
				if pv := callRecover(func() { okRef.Activate(cx) }); pv == nil {
					t.Error("Ref.Activate during Build/VerifyReadOnly must panic")
				}
				if cx.win != nil {
					if pv := callRecover(func() { okRef.Activate(&Cx{win: cx.win}) }); pv == nil {
						t.Error("winOnlyCx Ref.Activate during Build must panic")
					}
				}
				return Column(
					Div().Ref(okRef).Focusable(true).Action(actFire).Style(NewStyle().Width(60).Height(30).Build()).
						OnClick(func(*Cx) { clickHits++ }),
					Div().Ref(blkRef).Focusable(true).BlockActivation(true).Style(NewStyle().Width(60).Height(30).Build()).
						OnClick(func(*Cx) { clickHits++ }),
					Div().Ref(exRef).Focusable(true).ExcludeFocus(true).Action(actFire).Style(NewStyle().Width(60).Height(30).Build()).
						OnClick(func(*Cx) { clickHits++ }),
					Div().Ref(dynRef).Focusable(true).ExcludeFocus(excludeDyn.Get(cx)).Action(actFire).Style(NewStyle().Width(60).Height(30).Build()).
						OnClick(func(c *Cx) {
							clickHits++
							if dynOnClickHook != nil {
								dynOnClickHook(c)
							}
						}),
				)
			}),
		})
		defer hc1.Close()

		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  100,
			Height: 100,
			Root: Div().Ref(otherWinRef).Focusable(true).Style(NewStyle().Width(40).Height(30).Build()).
				OnClick(func(*Cx) { clickHits++ }),
		})
		defer hc2.Close()

		cx1 := &Cx{app: app, win: hc1.win}
		// Nil guards.
		var nilRef *Ref
		nilRef.Activate(cx1)
		okRef.Activate(nil)
		// Windowless / unbound / cross-window / excluded / blocked no-ops.
		okRef.Activate(&Cx{app: app})
		unboundRef.Activate(cx1)
		otherWinRef.Activate(cx1)
		blkRef.Activate(cx1)
		exRef.Activate(cx1)
		if clickHits != 0 || actionHits != 0 {
			t.Fatalf("blocked/invalid Ref.Activate triggered side effects: click=%d action=%d", clickHits, actionHits)
		}

		// Hidden / inactive window no-ops.
		hc1.win.hide()
		okRef.Activate(cx1)
		hc1.win.show()
		hc1.win.setActive(false)
		okRef.Activate(cx1)
		hc1.win.setActive(true)
		if clickHits != 0 || actionHits != 0 {
			t.Fatalf("hidden/inactive Ref.Activate triggered side effects: click=%d action=%d", clickHits, actionHits)
		}

		// Live active window + winOnlyCx normal activation triggers onClick + actionCall.
		okRef.Activate(&Cx{win: hc1.win})
		if clickHits != 1 || actionHits != 1 {
			t.Fatalf("live Ref.Activate mismatch: click=%d action=%d, want 1/1", clickHits, actionHits)
		}

		// Active revoked dispatch stack (hide->show bumps hideGen while window stays visible+active):
		// Ref.Activate must hit inActiveDispatchRevoked() and be a strict no-op.
		hc1.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hc1.win.hide()
		hc1.win.show()
		if !hc1.win.isVisibleActive() || !hc1.win.input.inActiveDispatchRevoked() {
			t.Fatal("expected visible active window with revoked active dispatch stack")
		}
		okRef.Activate(cx1)
		hc1.win.finishInputDispatch(true)
		if clickHits != 1 || actionHits != 1 {
			t.Fatalf("revoked-dispatch Ref.Activate triggered side effects: click=%d action=%d", clickHits, actionHits)
		}

		// Post-onClick re-validation in dispatchDepth == 0 (Ref.Activate):
		// 1) Window deactivation inside onClick must suppress trailing actionCall.
		beforeClick, beforeAct := clickHits, actionHits
		dynOnClickHook = func(*Cx) { hc1.win.setActive(false) }
		dynRef.Activate(cx1)
		hc1.win.setActive(true)
		if clickHits != beforeClick+1 || actionHits != beforeAct {
			t.Fatalf("post-onClick deactivate leaked action: click=%d action=%d", clickHits-beforeClick, actionHits-beforeAct)
		}

		// 2) Hide->show cycle inside onClick bumps hideGen while staying visible+active: must suppress trailing actionCall.
		beforeClick, beforeAct = clickHits, actionHits
		dynOnClickHook = func(*Cx) {
			hc1.win.hide()
			hc1.win.show()
		}
		dynRef.Activate(cx1)
		if clickHits != beforeClick+1 || actionHits != beforeAct {
			t.Fatalf("post-onClick hideGen bump leaked action: click=%d action=%d", clickHits-beforeClick, actionHits-beforeAct)
		}

		// 2b) Deactivate->reactivate cycle inside onClick bumps deactivateGen while staying visible+active:
		// must suppress trailing actionCall even when dispatchDepth == 0.
		beforeClick, beforeAct = clickHits, actionHits
		dynOnClickHook = func(*Cx) {
			hc1.win.setActive(false)
			hc1.win.setActive(true)
		}
		dynRef.Activate(cx1)
		if clickHits != beforeClick+1 || actionHits != beforeAct {
			t.Fatalf("post-onClick deactivateGen bump leaked action: click=%d action=%d", clickHits-beforeClick, actionHits-beforeAct)
		}

		// 3) Synchronous frame commit inside onClick bumps commitGen and excludes focus: must suppress trailing actionCall.
		beforeClick, beforeAct = clickHits, actionHits
		dynOnClickHook = func(*Cx) {
			excludeDyn.Set(true)
			hc1.Frame()
		}
		dynRef.Activate(cx1)
		excludeDyn.Set(false)
		hc1.Frame()
		if clickHits != beforeClick+1 || actionHits != beforeAct {
			t.Fatalf("post-onClick commitGen bump leaked action: click=%d action=%d", clickHits-beforeClick, actionHits-beforeAct)
		}

		// 4) Direct in-place flagFocusExcluded / flagBlockActivation mutation without frame commit
		// exercises the post-onClick live node re-check branch directly.
		for _, flag := range []nodeFlags{flagFocusExcluded, flagBlockActivation} {
			beforeClick, beforeAct = clickHits, actionHits
			f := flag
			dynOnClickHook = func(*Cx) {
				if n := hc1.win.pipeline.tree.arena.resolve(dynRef.NodeID()); n != nil {
					n.flags |= f
				}
			}
			dynRef.Activate(cx1)
			if n := hc1.win.pipeline.tree.arena.resolve(dynRef.NodeID()); n != nil {
				n.flags &^= f
			}
			if clickHits != beforeClick+1 || actionHits != beforeAct {
				t.Fatalf("post-onClick node flag %#x leaked action: click=%d action=%d", f, clickHits-beforeClick, actionHits-beforeAct)
			}
		}
		dynOnClickHook = nil

		// Pointer click on ExcludeFocus(true) node must still dispatch both onClick and actionCall
		// (requireFocusEligible=false for pointer/semantic activation).
		beforeClick, beforeAct = clickHits, actionHits
		exNode := hc1.win.pipeline.tree.arena.resolve(exRef.NodeID())
		if exNode == nil {
			t.Fatal("expected live exRef node")
		}
		pt := Point{X: exNode.bounds.X + exNode.bounds.Width/2, Y: exNode.bounds.Y + exNode.bounds.Height/2}
		hc1.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt})
		hc1.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pt})
		if clickHits != beforeClick+1 || actionHits != beforeAct+1 {
			t.Fatalf("pointer click on ExcludeFocus node mismatch: click=%d action=%d, want 1/1", clickHits-beforeClick, actionHits-beforeAct)
		}

		// Closed window no-op.
		beforeClick = clickHits
		hc2.Close()
		otherWinRef.Activate(&Cx{app: app, win: hc2.win})
		if clickHits != beforeClick {
			t.Fatalf("closed window Ref.Activate fired click: delta=%d", clickHits-beforeClick)
		}

		// P2-6: Live window (!w.closed, visible & active) bound to a closed App (!app.isAlive()):
		// detach from deadApp.windows before closeApp() so win stays open while deadApp transitions to appClosed.
		deadApp := NewApp()
		var deadAppOnErrs []error
		deadApp.OnError(func(err error) { deadAppOnErrs = append(deadAppOnErrs, err) })
		deadClicks := 0
		deadRef := NewRef()
		hcLiveWinDeadApp := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    deadApp,
			Width:  120,
			Height: 80,
			Root: Div().Ref(deadRef).Focusable(true).Action(actFire).Style(NewStyle().Width(50).Height(30).Build()).
				OnClick(func(*Cx) { deadClicks++ }),
		})
		deadApp.windows = nil
		deadApp.closeApp()
		if hcLiveWinDeadApp.win.closed || !hcLiveWinDeadApp.win.isVisibleActive() || deadApp.isAlive() {
			t.Fatalf("expected live visible active window with dead App: closed=%v visActive=%v alive=%v",
				hcLiveWinDeadApp.win.closed, hcLiveWinDeadApp.win.isVisibleActive(), deadApp.isAlive())
		}
		deadCx := &Cx{app: deadApp, win: hcLiveWinDeadApp.win}
		if err := deadCx.Dispatch(actFire); !errors.Is(err, context.Canceled) {
			t.Fatalf("live-win/dead-app Cx.Dispatch err = %v, want context.Canceled", err)
		}
		if len(deadAppOnErrs) != 0 || len(hcLiveWinDeadApp.win.errLedger.entries) != 0 || len(deadApp.errLedger.entries) != 0 {
			t.Fatalf("live-win/dead-app Cx.Dispatch recorded errors: onErr=%d winLedger=%d appLedger=%d",
				len(deadAppOnErrs), len(hcLiveWinDeadApp.win.errLedger.entries), len(deadApp.errLedger.entries))
		}
		deadRef.Activate(deadCx)
		if deadClicks != 0 {
			t.Fatalf("live-win/dead-app Ref.Activate fired click: %d", deadClicks)
		}
		hcLiveWinDeadApp.Close()
	})
}

func TestSemanticsReadOnlyDoesNotBlockPhysicalInput(t *testing.T) {
	t.Parallel()

	semOnlyClicks := 0
	physBlockedClicks := 0
	roBtnClicks := 0
	semOnlyRef := NewRef()
	physBlockedRef := NewRef()
	roBtnRef := NewRef()

	boxStyle := NewStyle().Width(60).Height(30).Build()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:  200,
		Height: 160,
		Root: Column(
			// Pure semantic ReadOnly checkbox without BlockActivation(true):
			// physical clicks and Space pass through, semantic toggle/activate/press are rejected.
			WithSemantics(NewSemantics().Role(RoleCheckbox).ReadOnly(true).Build(),
				Div().ID("sem-ro-cb").Ref(semOnlyRef).Focusable(true).Style(boxStyle).
					OnClick(func(*Cx) { semOnlyClicks++ })),
			// Control-managed physical read-only: BlockActivation(true) + semantic ReadOnly(true).
			WithSemantics(NewSemantics().Role(RoleCheckbox).ReadOnly(true).Build(),
				Div().ID("phys-ro-cb").Ref(physBlockedRef).Focusable(true).BlockActivation(true).Style(boxStyle).
					OnClick(func(*Cx) { physBlockedClicks++ })),
			// Non-toggle ReadOnly button: semantic activate remains allowed.
			WithSemantics(NewSemantics().Role(RoleButton).ReadOnly(true).Build(),
				Div().ID("ro-btn").Ref(roBtnRef).Focusable(true).Style(boxStyle).
					OnClick(func(*Cx) { roBtnClicks++ })),
		),
	})
	defer hc.Close()

	clickNode := func(ref *Ref) {
		n := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
		pt := Point{X: n.bounds.X + n.bounds.Width/2, Y: n.bounds.Y + n.bounds.Height/2}
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: pt})
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Primary: true, Button: PointerButtonPrimary, Position: pt})
		hc.Frame()
	}

	// 1. Pure semantic ReadOnly checkbox allows physical click and Space.
	clickNode(semOnlyRef)
	if semOnlyClicks != 1 {
		t.Fatalf("pure semantic ReadOnly checkbox blocked physical click: got %d, want 1", semOnlyClicks)
	}
	hc.win.requestFocusRef(semOnlyRef)
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.Frame()
	if semOnlyClicks != 2 {
		t.Fatalf("pure semantic ReadOnly checkbox blocked physical Space: got %d, want 2", semOnlyClicks)
	}

	// 2. Semantic toggle/activate/press are all rejected on ReadOnly toggle role.
	tree := hc.win.pipeline.tree
	semOnlyNode := tree.arena.resolve(semOnlyRef.NodeID())
	if semanticActionAllowed(tree, semOnlyNode, semActToggle) {
		t.Fatal("semanticActionAllowed(toggle) must be false on ReadOnly checkbox")
	}
	if semanticActionAllowed(tree, semOnlyNode, semActActivate) {
		t.Fatal("semanticActionAllowed(activate) must be false on ReadOnly checkbox")
	}
	for _, op := range []string{"toggle", "activate", "press"} {
		if hc.win.performSemanticAction("sem-ro-cb", op, "") {
			t.Fatalf("performSemanticAction(%q) unexpectedly succeeded on ReadOnly checkbox", op)
		}
	}
	if semOnlyClicks != 2 {
		t.Fatalf("rejected semantic actions fired click: got %d, want 2", semOnlyClicks)
	}
	sn, ok := tree.sem.tree.Find("sem-ro-cb")
	if !ok || !sn.ReadOnly() {
		t.Fatalf("expected ReadOnly SemNode for sem-ro-cb, got ok=%v ro=%v", ok, sn.ReadOnly())
	}
	for act := range sn.Actions() {
		if act == "toggle" || act == "activate" {
			t.Fatalf("ReadOnly checkbox must not expose %q semantic action", act)
		}
	}

	// 3. Explicit BlockActivation(true) blocks physical click, Space, and semantic actions.
	clickNode(physBlockedRef)
	hc.win.requestFocusRef(physBlockedRef)
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: KeySpace})
	hc.Frame()
	if hc.win.performSemanticAction("phys-ro-cb", "toggle", "") {
		t.Fatal("performSemanticAction(toggle) unexpectedly succeeded on BlockActivation+ReadOnly checkbox")
	}
	if physBlockedClicks != 0 {
		t.Fatalf("BlockActivation+ReadOnly checkbox fired click: got %d, want 0", physBlockedClicks)
	}

	// 4. Non-toggle ReadOnly button still permits semantic activate.
	if !hc.win.performSemanticAction("ro-btn", "activate", "") || roBtnClicks != 1 {
		t.Fatalf("ReadOnly button semantic activate failed: clicks=%d, want 1", roBtnClicks)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestSemanticsDisabledDoesNotBlockPhysicalActivation(t *testing.T) {
	t.Parallel()

	app := NewApp()
	defer app.closeApp()
	shortcutAct := NewAction("sem.dis.shortcut", Interact)
	if err := app.BindKeys(Key("ctrl-k", shortcutAct)); err != nil {
		t.Fatalf("BindKeys: %v", err)
	}

	semOnlyClicks, physBlockedClicks, shortcutHits := 0, 0, 0
	semOnlyRef, physBlockedRef := NewRef(), NewRef()
	boxStyle := NewStyle().Width(60).Height(30).Build()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 120,
		Root: Column(
			WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
				Div().ID("sem-dis-btn").Ref(semOnlyRef).Focusable(true).Style(boxStyle).
					On(shortcutAct.Handle(func(*Cx) error { shortcutHits++; return nil })).
					OnClick(func(*Cx) { semOnlyClicks++ })),
			WithSemantics(NewSemantics().Role(RoleButton).Disabled(true).Build(),
				Div().ID("phys-dis-btn").Ref(physBlockedRef).Focusable(true).BlockActivation(true).Style(boxStyle).
					OnClick(func(*Cx) { physBlockedClicks++ })),
		),
	})
	defer hc.Close()
	aw := hc.win.agentWindow()

	for _, tc := range []struct {
		id         string
		ref        *Ref
		clicks     *int
		wantClicks int
	}{
		{id: "sem-dis-btn", ref: semOnlyRef, clicks: &semOnlyClicks, wantClicks: 3},
		{id: "phys-dis-btn", ref: physBlockedRef, clicks: &physBlockedClicks},
	} {
		sendMouseClickNode(t, hc, tc.ref)
		hc.Blur()
		hc.Settle()
		if !hc.PerformAction(tc.id, "focus", "") {
			t.Fatalf("%s: semantic focus must stay allowed", tc.id)
		}
		hc.Settle()
		expectFocusNode(t, hc, tc.ref, tc.id+" semantic focus")
		hc.win.sendKey(KeyEvent{Key: KeySpace})
		hc.win.sendKey(KeyEvent{Key: KeyEnter})
		hc.Settle()
		if *tc.clicks != tc.wantClicks {
			t.Fatalf("%s: click+Space+Enter fired %d times, want %d", tc.id, *tc.clicks, tc.wantClicks)
		}

		for _, op := range []string{"activate", "press"} {
			if hc.PerformAction(tc.id, op, "") {
				t.Fatalf("%s: PerformAction(%q) must be rejected", tc.id, op)
			}
		}
		res := aw.Act(corebridge.AgentActRequest{
			Rev: aw.WaitState().SemRev, Target: tc.id, Op: "activate", GrantedCap: corebridge.AgentCapMutate,
		})
		if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
			t.Fatalf("%s: Act(activate) = %+v, want disabled/Executed=false", tc.id, res)
		}
		if *tc.clicks != tc.wantClicks {
			t.Fatalf("%s: rejected semantic actions fired click: got %d, want %d", tc.id, *tc.clicks, tc.wantClicks)
		}
	}

	hc.win.requestFocusRef(semOnlyRef)
	hc.Settle()
	hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
	hc.Settle()
	if shortcutHits != 1 {
		t.Fatalf("physical shortcut hits = %d, want 1", shortcutHits)
	}
	res := aw.Invoke(corebridge.AgentInvokeRequest{Action: "sem.dis.shortcut", GrantedCap: corebridge.AgentCapInteract})
	if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed || shortcutHits != 1 {
		t.Fatalf("Invoke from semantic-disabled focus = %+v hits=%d, want disabled/Executed=false/hits=1", res, shortcutHits)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestSemanticsDisabledEditableTextPhysicalBoundary(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		readOnly bool
	}{
		{name: "semantic_disabled_only"},
		{name: "semantic_disabled_physical_read_only", readOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := NewTextFieldState("base")
			hc := newIMEHeadless(t, WithSemantics(NewSemantics().Disabled(true).Build(),
				EditableText(EditableTextSpec{State: st, LineLimits: SingleLine(), ReadOnly: tc.readOnly}).
					ID("ed").Style(imeFieldStyle())), 260, 100)
			hc.win.setIMECaptureHook(&spyIMECommitSink{})
			if !hc.PerformAction("ed", "focus", "") {
				t.Fatal("semantic focus must stay allowed")
			}
			hc.SettleSync()
			nid, err := hc.win.pipeline.tree.lookupByID("ed")
			if err != nil || hc.FocusedNode() != uint64(nid) {
				t.Fatalf("semantic focus: focused=%d node=%d err=%v", hc.FocusedNode(), nid, err)
			}

			mod := modKeyForOS(runtime.GOOS)
			for _, step := range []struct {
				name string
				run  func()
				want string
			}{
				{name: "text input", run: func() { hc.win.sendText("A") }, want: "baseA"},
				{name: "printable key", run: func() { hc.win.sendKey(KeyEvent{Key: "b", Text: "b"}) }, want: "baseAb"},
				{name: "Backspace", run: func() { hc.win.sendKey(KeyEvent{Key: KeyBackspace}) }, want: "baseA"},
				{name: "platform paste", run: func() { hc.win.deliverPaste(platform.PasteData{Text: "P", HasText: true}) }, want: "baseAP"},
				{name: "Mod+V", run: func() {
					if err := hc.SetClipboardData(corebridge.ClipboardDataDTO{Text: "V", HasText: true}); err != nil {
						t.Fatalf("SetClipboardData: %v", err)
					}
					hc.win.sendKey(KeyEvent{Key: "v", Modifiers: mod})
				}, want: "baseAPV"},
				{name: "IME composition", run: func() {
					hc.win.sendPreedit("ni", 2)
					hc.Frame()
					if hc.win.ime.comp.active == tc.readOnly {
						t.Fatalf("composition active = %t, want %t", hc.win.ime.comp.active, !tc.readOnly)
					}
					hc.win.sendIMECommit(platform.IMECommitEvent{Session: hc.win.ime.session.id, FromComposition: true, Text: "你"})
				}, want: "baseAPV你"},
			} {
				step.run()
				hc.Settle()
				want := step.want
				if tc.readOnly {
					want = "base"
				}
				if got := st.PeekText(); got != want {
					t.Fatalf("%s: text = %q, want %q", step.name, got, want)
				}
			}
			if live := hc.win.ime.session.id != 0; live == tc.readOnly {
				t.Fatalf("live IME session = %t, want %t", live, !tc.readOnly)
			}

			before := st.PeekText()
			if hc.PerformAction("ed", "set_value", "rejected") {
				t.Fatal("PerformAction(set_value) must be rejected")
			}
			aw := hc.win.agentWindow()
			res := aw.Act(corebridge.AgentActRequest{
				Rev: aw.WaitState().SemRev, Target: "ed", Op: "set_value",
				ValueString: "rejected", ValueIsString: true, GrantedCap: corebridge.AgentCapMutate,
			})
			if res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
				t.Fatalf("Act(set_value) = %+v, want disabled/Executed=false", res)
			}
			if got := st.PeekText(); got != before {
				t.Fatalf("rejected semantic writes changed text: %q -> %q", before, got)
			}
			assertSettledOracle(t, hc, "semantic disabled editing")
		})
	}
}

func TestKeyDispatchSemDisabledModalActionAndStopAt(t *testing.T) {
	t.Parallel()

	// 1. Plain modal:
	//    - L1 P1.1: sem-disabled .Action inside modal is pruned for skipSemDisabled=true
	//      (agent Invoke returns AgentErrDisabled and outer/App handler never runs),
	//      while physical dispatch (skipSemDisabled=false) is unchanged and enabled child
	//      inside sem-disabled container still penetrates.
	//    - L2 P1.1: sem-disabled modal root with local .On handler MUST NOT cross stopAt
	//      to hit outer ancestor .On handler.
	t.Run("plain_modal_prune_and_stopAt", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		prunedAct := NewAction("sd.pruned", Read)
		childAct := NewAction("sd.child", Read)
		stopAct := NewAction("sd.stop", Read)

		var trace []string
		app.On(prunedAct.Handle(func(*Cx) error { trace = append(trace, "app-pruned"); return nil }))
		modalRef, fromRef := NewRef(), NewRef()
		root := Div(
			Div(
				WithSemantics(
					NewSemantics().Role(RoleDialog).Disabled(true).Build(),
					Div(
						Div().Ref(fromRef).Style(NewStyle().Width(20).Height(20).Build()),
						WithSemantics(
							NewSemantics().Role(RoleButton).Disabled(true).Build(),
							Div().Action(prunedAct),
						),
						Div().Action(childAct),
					).Ref(modalRef).
						On(stopAct.Handle(func(*Cx) error { trace = append(trace, "modal-stop"); return nil })).
						Style(NewStyle().Width(80).Height(80).Build()),
				),
			).On(prunedAct.Handle(func(*Cx) error { trace = append(trace, "outer-pruned"); return nil })).
				On(childAct.Handle(func(*Cx) error { trace = append(trace, "outer-child"); return nil })).
				On(stopAct.Handle(func(*Cx) error { trace = append(trace, "outer-stop"); return nil })),
		).Style(NewStyle().Width(100).Height(100).Build())

		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root, Width: 100, Height: 100})
		defer hc.Close()
		modal := hc.win.pipeline.tree.arena.resolve(modalRef.NodeID())
		fromID := fromRef.NodeID()

		// L1 P1.1: skipSemDisabled=true prunes sem-disabled .Action binding -> errModalBlockedAction.
		trace = nil
		if handled, err := hc.win.dispatchIndirectInScopeMode(fromID, prunedAct, modal, true); handled || !errors.Is(err, errModalBlockedAction) || len(trace) != 0 {
			t.Fatalf("prunedAct(skipSem=true) = (%v, %v, %v), want (false, errModalBlockedAction, [])", handled, err, trace)
		}
		// Physical dispatch (skipSemDisabled=false) unchanged.
		trace = nil
		if handled, err := hc.win.dispatchIndirectInScope(fromID, prunedAct, modal); !handled || err != nil || !slices.Equal(trace, []string{"outer-pruned"}) {
			t.Fatalf("prunedAct(physical) = (%v, %v, %v), want (true, nil, [outer-pruned])", handled, err, trace)
		}
		// Enabled child inside sem-disabled container still penetrates.
		trace = nil
		if handled, err := hc.win.dispatchIndirectInScopeMode(fromID, childAct, modal, true); !handled || err != nil || !slices.Equal(trace, []string{"outer-child"}) {
			t.Fatalf("childAct(skipSem=true) = (%v, %v, %v), want (true, nil, [outer-child])", handled, err, trace)
		}
		// L2 P1.1: modal root itself is sem-disabled with local .On(stopAct), no .Action(stopAct);
		// skipping modal root MUST still break at stopAt and never invoke outer-stop.
		trace = nil
		if handled, err := hc.win.dispatchIndirectInScopeMode(fromID, stopAct, modal, true); handled || !errors.Is(err, errModalBlockedAction) || len(trace) != 0 {
			t.Fatalf("stopAct(skipSem=true) = (%v, %v, %v), want (false, errModalBlockedAction, [])", handled, err, trace)
		}
		// Direct map check: errSemDisabledAction maps to AgentErrDisabled.
		if res := hc.win.mapInvokeDispatchResult(false, errSemDisabledAction, 0, 0); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Executed {
			t.Fatalf("mapInvokeDispatchResult(errSemDisabledAction) = %+v, want disabled/Executed=false", res)
		}
	})

	// 2. Overlay modal + attached overlay:
	//    - L1 P1.1: modalScopeHasActionBindingMode prunes sem-disabled .Action binding in attached overlay.
	//    - L2 P1.1 + dual-review P2: attached overlay hop root sem-disabled with local .On skips cleanly,
	//      breaks at curOv stopAt, and preserves blockedBySemDisabled when modalOrigin == nil.
	t.Run("overlay_modal_prune_stopAt_and_nil_origin", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		ovAct := NewAction("sd.ovAct", Read)
		var outerHits int
		app.On(ovAct.Handle(func(*Cx) error { outerHits++; return nil }))

		modalBoxRef, attTrigRef, attInnerRef := NewRef(), NewRef(), NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 160,
			Root: Div(
				Overlay(OverlaySpec{
					Modal: true,
					Content: func(*Cx) Element {
						return Div(
							Div().Ref(attTrigRef).Style(NewStyle().Width(20).Height(20).Build()),
							Overlay(OverlaySpec{
								AnchorRef: attTrigRef,
								Content: func(*Cx) Element {
									return WithSemantics(
										NewSemantics().Role(RoleGroup).Disabled(true).Build(),
										Div(
											Div().Ref(attInnerRef).Style(NewStyle().Width(20).Height(20).Build()),
											WithSemantics(
												NewSemantics().Role(RoleButton).Disabled(true).Build(),
												Div().Action(ovAct),
											),
										).On(ovAct.Handle(func(*Cx) error { outerHits++; return nil })).
											Style(NewStyle().Width(60).Height(40).Build()),
									)
								},
							}),
						).Ref(modalBoxRef).
							On(ovAct.Handle(func(*Cx) error { outerHits++; return nil })).
							Style(NewStyle().Width(100).Height(80).Build())
					},
				}),
			).On(ovAct.Handle(func(*Cx) error { outerHits++; return nil })),
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		modal := activeModalNode(tree)
		if modal == nil || !modal.isOverlayHost() {
			t.Fatalf("expected active independent overlay modal, got %v", modal)
		}
		attInner := tree.arena.resolve(attInnerRef.NodeID())
		if attInner == nil {
			t.Fatal("missing attached overlay inner node")
		}
		enc := enclosingOverlay(attInner)
		if enc == nil || !isAttachedToModal(enc.overlayCold(), modal.id) {
			t.Fatalf("expected attached overlay child of modal, got %v", enc)
		}
		meta, _ := validActionCallMeta(ovAct)
		if modalScopeHasActionBindingMode(tree, modal, meta, true) {
			t.Fatal("modalScopeHasActionBindingMode(skipSem=true) must prune sem-disabled .Action")
		}
		if !modalScopeHasActionBindingMode(tree, modal, meta, false) {
			t.Fatal("modalScopeHasActionBindingMode(skipSem=false) must preserve physical binding")
		}
		// Dual-review P2: disable modal and its origin candidates so modalOrigin == nil after attached hop skipped sem-disabled handler.
		modalBox := tree.arena.resolve(modalBoxRef.NodeID())
		attTrig := tree.arena.resolve(attTrigRef.NodeID())
		modal.flags |= flagDisabled
		modalBox.flags |= flagDisabled
		attTrig.flags |= flagDisabled
		handled, blocked, err := hc.win.dispatchAttachedOverlayChainMode(tree, attInner, enc, ovAct, modal, true)
		modal.flags &^= flagDisabled
		modalBox.flags &^= flagDisabled
		attTrig.flags &^= flagDisabled
		if handled || !blocked || err != nil || outerHits != 0 {
			t.Fatalf("attached hop with nil modalOrigin = (handled=%v blocked=%v err=%v hits=%d), want (false, true, nil, 0)",
				handled, blocked, err, outerHits)
		}
		// Attached hop stopAt boundary check.
		outerHits = 0
		if h, b, e := hc.win.dispatchNodeChainOnlyMode(attInner, ovAct, enc, true); h || !b || e != nil || outerHits != 0 {
			t.Fatalf("attached hop stopAt = (%v, %v, %v, hits=%d), want (false, true, nil, 0)", h, b, e, outerHits)
		}
		// Plain nil-modal chain with no outer/app handler returns errSemDisabledAction.
		onlyAct := NewAction("sd.onlySem", Read)
		onlyRef := NewRef()
		hcOnly := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  100,
			Height: 100,
			Root: WithSemantics(
				NewSemantics().Role(RoleButton).Disabled(true).Build(),
				Div().Ref(onlyRef).On(onlyAct.Handle(func(*Cx) error { t.Fatal("sem-disabled handler ran"); return nil })),
			),
		})
		defer hcOnly.Close()
		if h, err := hcOnly.win.dispatchIndirectInScopeMode(onlyRef.NodeID(), onlyAct, nil, true); h || !errors.Is(err, errSemDisabledAction) {
			t.Fatalf("nil-modal skipped sem-disabled = (%v, %v), want (false, errSemDisabledAction)", h, err)
		}
	})
}
