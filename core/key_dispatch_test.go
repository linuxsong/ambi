package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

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

type validationWrapErr struct {
	cause error
}

func (e validationWrapErr) Error() string { return "validation: " + e.cause.Error() }
func (e validationWrapErr) Unwrap() error { return e.cause }
func (e validationWrapErr) Is(target error) bool {
	return any(target) == any(ErrInvalidInput)
}

type emptyMultiInvalidErr struct{}

func (emptyMultiInvalidErr) Error() string   { return "empty-multi-invalid" }
func (emptyMultiInvalidErr) Unwrap() []error { return []error{nil} }
func (emptyMultiInvalidErr) Is(target error) bool {
	return any(target) == any(ErrInvalidInput)
}

type multiInvalidWithSibling struct {
	errs []error
}

func (e multiInvalidWithSibling) Error() string   { return "multi-invalid-sibling" }
func (e multiInvalidWithSibling) Unwrap() []error { return e.errs }
func (e multiInvalidWithSibling) Is(target error) bool {
	return any(target) == any(ErrInvalidInput)
}

type recursiveMultiErr struct {
	errs []error
}

func (e recursiveMultiErr) Error() string   { return "recursive-multi" }
func (e recursiveMultiErr) Unwrap() []error { return e.errs }
func (e recursiveMultiErr) Is(target error) bool {
	for _, sub := range e.errs {
		if errors.Is(sub, target) {
			return true
		}
	}
	return false
}

type dispatchSliceErr []string

func (e dispatchSliceErr) Error() string { return strings.Join(e, ",") }

type funcErr func() string

func (f funcErr) Error() string {
	if f == nil {
		return "nil-func-err"
	}
	return f()
}

type structFuncErr struct {
	msg string
	fn  func()
}

func (e structFuncErr) Error() string { return e.msg }

type boxErr struct {
	detail any
}

func (e boxErr) Error() string { return "box-err" }

type exportedBoxErr struct {
	Detail any
}

func (e exportedBoxErr) Error() string { return "exported-box-err" }

type exportedValidationWrapErr struct {
	Cause error
}

func (e exportedValidationWrapErr) Error() string        { return "exp-validation: " + e.Cause.Error() }
func (e exportedValidationWrapErr) Unwrap() error        { return e.Cause }
func (e exportedValidationWrapErr) Is(target error) bool { return any(target) == any(ErrInvalidInput) }

type floatErr float64

func (e floatErr) Error() string { return fmt.Sprintf("float:%v", float64(e)) }

type sliceMultiErr []error

func (e sliceMultiErr) Error() string   { return "slice-multi" }
func (e sliceMultiErr) Unwrap() []error { return e }

type nilUnwrapErr struct{}

func (nilUnwrapErr) Error() string { return "nil-unwrap" }
func (nilUnwrapErr) Unwrap() error { return nil }

func wrapNTimes(err error, n int) error {
	cur := err
	for i := range n {
		cur = fmt.Errorf("wrap-%d: %w", i, cur)
	}
	return cur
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

		// L4 binding with no handler or blocked by modal must NOT report OnError.
		unboundAct := NewAction("doc.unbound", Mutate)
		_ = app.BindKeys(Key("ctrl-k", unboundAct))
		hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
		hc.Frame()
		if len(onErrs) != 0 {
			t.Fatalf("L4 unhandled/modal-blocked binding reported OnError: %v", onErrs)
		}
	})

	t.Run("single_report_lossless_22_error_filter_and_close_window_semantics", func(t *testing.T) {
		t.Parallel()
		persistErr := errors.New("persist-failed")
		errA := errors.New("err-a")
		errB := errors.New("err-b")
		innerFailErr := errors.New("inner-fail")

		actInnerFail := NewAction("e.innerFail", Mutate)
		actInnerInvalid := NewAction("e.innerInvalid", Mutate)
		actOuter := NewActionOf[func(*Cx) error]("e.outer", Mutate)
		actCloseBAndFail := NewAction("e.closeBAndFail", Mutate)
		actCloseAppAndFail := NewAction("e.closeAppAndFail", Mutate)
		actCancel := NewAction("e.cancel", Mutate)

		app := NewApp()
		var onErrs []error
		app.OnError(func(err error) { onErrs = append(onErrs, err) })

		app.On(actInnerFail.Handle(func(*Cx) error { return innerFailErr }))
		app.On(actInnerInvalid.Handle(func(*Cx) error { return fmt.Errorf("bad arg: %w", ErrInvalidInput) }))
		app.On(actOuter.Handle(func(cx *Cx, fn func(*Cx) error) error { return fn(cx) }))
		app.On(actCancel.Handle(func(*Cx) error { return context.Canceled }))

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 120,
			Root:   Div().Focusable(true).Action(actCancel).Style(NewStyle().Width(60).Height(30).Build()),
		})
		defer hc.Close()
		cx := &Cx{app: app, win: hc.win}

		resetObs := func() {
			onErrs = nil
			hc.win.errLedger.reset()
			app.errLedger.reset()
		}

		// Produce a stale foreign token error from an independent App stack.
		foreignApp := NewApp()
		hcForeign := newTestHeadless(t, corebridge.HeadlessConfig{App: foreignApp, Width: 80, Height: 80, Root: Div()})
		var staleTokenErr error
		actForeignInner := NewAction("f.inner", Mutate)
		actForeignOuter := NewAction("f.outer", Mutate)
		foreignApp.On(actForeignInner.Handle(func(*Cx) error { return errors.New("foreign-inner") }))
		foreignApp.On(actForeignOuter.Handle(func(fcx *Cx) error {
			staleTokenErr = fcx.Dispatch(actForeignInner)
			return nil
		}))
		_ = (&Cx{app: foreignApp, win: hcForeign.win}).Dispatch(actForeignOuter)
		hcForeign.Close()
		foreignApp.closeApp()

		// 1. errors.Join(cx.Dispatch(ActionCall{}), persistErr) -> OnError == 1 (persistErr)
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error { return errors.Join(c.Dispatch(nil), persistErr) }))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 1 OnError = %v, want [persistErr]", onErrs)
		}

		// 2. errors.Join(fmt.Errorf("bad: %w", ErrInvalidInput), persistErr) -> 1 ledger + 1 OnError(persistErr)
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return errors.Join(fmt.Errorf("bad: %w", ErrInvalidInput), persistErr)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) || errors.Is(onErrs[0], ErrInvalidInput) {
			t.Fatalf("case 2 OnError = %v, want pure [persistErr]", onErrs)
		}

		// 3. errors.Join(validationWrapErr{cause: strconv.ErrSyntax}, persistErr)
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return errors.Join(validationWrapErr{cause: strconv.ErrSyntax}, persistErr)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 3 OnError = %v", onErrs)
		}

		// 4. 65-deep wrapper chain around Join(ErrInvalidInput, persistErr)
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return wrapNTimes(errors.Join(fmt.Errorf("bad: %w", ErrInvalidInput), persistErr), 65)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 4 (65-deep) OnError = %v", onErrs)
		}

		// 5. errors.Join(fmt.Errorf("outer: %w", emptyMultiInvalidErr{}), persistErr)
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return errors.Join(fmt.Errorf("outer: %w", emptyMultiInvalidErr{}), persistErr)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 5 OnError = %v", onErrs)
		}

		// 6 & 7. validationWrapErr{cause: errors.Join(persistErr)} and multiInvalidWithSibling{errs: []error{persistErr}}
		for name, mk := range map[string]func() error{
			"case6": func() error { return validationWrapErr{cause: errors.Join(persistErr)} },
			"case7": func() error { return multiInvalidWithSibling{errs: []error{persistErr}} },
		} {
			resetObs()
			_ = cx.Dispatch(actOuter.With(func(*Cx) error { return mk() }))
			if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
				t.Fatalf("%s OnError = %v", name, onErrs)
			}
			foundInv := false
			for _, le := range hc.win.errLedger.entries {
				if errors.Is(le, ErrInvalidInput) {
					foundInv = true
				}
			}
			if !foundInv {
				t.Fatalf("%s did not record ErrInvalidInput in ledger: %v", name, hc.win.errLedger.entries)
			}
		}

		// 8 & 9. pruned==true with staleTokenErr + multiInvalidWithSibling / validationWrapErr + pure pruned branch ledger purity
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return errors.Join(staleTokenErr, multiInvalidWithSibling{errs: []error{persistErr}})
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) || errors.Is(onErrs[0], ErrInvalidInput) {
			t.Fatalf("case 8 OnError = %v", onErrs)
		}

		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return validationWrapErr{cause: errors.Join(staleTokenErr, persistErr)}
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) || errors.Is(onErrs[0], ErrInvalidInput) {
			t.Fatalf("case 9a OnError = %v", onErrs)
		}

		// Pure pruned branch (reportErr == nil && hasInvalid): ledger receives pure ErrInvalidInput (never leaks suppressed innerFailErr).
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return validationWrapErr{cause: errors.Join(c.Dispatch(actInnerFail))}
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], innerFailErr) {
			t.Fatalf("case 9b OnError = %v, want [innerFailErr]", onErrs)
		}
		if len(hc.win.errLedger.entries) != 2 || any(hc.win.errLedger.entries[1]) != any(ErrInvalidInput) {
			t.Fatalf("case 9b pure pruned ledger entry must be exact ErrInvalidInput, got %#v", hc.win.errLedger.entries)
		}

		// 9c. Single-chain validationWrapErr wrapping an already-recorded non-invalid error preserves outer ErrInvalidInput.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return validationWrapErr{cause: c.Dispatch(actInnerFail)}
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], innerFailErr) || errors.Is(onErrs[0], ErrInvalidInput) {
			t.Fatalf("case 9c single-chain outer invalid OnError = %v, want [innerFailErr]", onErrs)
		}
		if len(hc.win.errLedger.entries) != 2 || !errors.Is(hc.win.errLedger.entries[0], innerFailErr) || any(hc.win.errLedger.entries[1]) != any(ErrInvalidInput) {
			t.Fatalf("case 9c single-chain outer invalid ledger = %#v, want [innerFailErr, ErrInvalidInput]", hc.win.errLedger.entries)
		}

		// 9d. Nested validationWrapErr above errors.Join containing validationWrapErr{cause: innerFailErr} + persistErr
		//     must NOT pollute ancestor hasSuppressedInvalid or lose ErrInvalidInput.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return validationWrapErr{cause: errors.Join(validationWrapErr{cause: c.Dispatch(actInnerFail)}, persistErr)}
		}))
		if len(onErrs) != 2 || !errors.Is(onErrs[0], innerFailErr) || !errors.Is(onErrs[1], persistErr) || errors.Is(onErrs[1], ErrInvalidInput) {
			t.Fatalf("case 9d nested outer invalid OnError = %v, want [innerFailErr, persistErr]", onErrs)
		}
		if len(hc.win.errLedger.entries) != 3 || !errors.Is(hc.win.errLedger.entries[0], innerFailErr) ||
			any(hc.win.errLedger.entries[1]) != any(ErrInvalidInput) || !errors.Is(hc.win.errLedger.entries[2], persistErr) {
			t.Fatalf("case 9d nested outer invalid ledger = %#v, want [innerFailErr, ErrInvalidInput, persistErr]", hc.win.errLedger.entries)
		}

		// 10. Sibling isolation: suppressed invalid on left does not pollute right validationWrapErr.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return errors.Join(c.Dispatch(nil), validationWrapErr{cause: errors.Join(persistErr)})
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 10 OnError = %v", onErrs)
		}

		// 11. Recursive Is multi-error wrapper containing suppressed invalid + persistErr -> 0 double ledger!
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return recursiveMultiErr{errs: []error{c.Dispatch(nil), persistErr}}
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 11 OnError = %v", onErrs)
		}
		invCount := 0
		for _, le := range hc.win.errLedger.entries {
			if errors.Is(le, ErrInvalidInput) {
				invCount++
			}
		}
		if invCount != 1 {
			t.Fatalf("case 11 recursive Is double-counted ErrInvalidInput: count=%d entries=%v", invCount, hc.win.errLedger.entries)
		}

		// 12 & 13. Wrapped join and multi kept errors (errA, errB).
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return fmt.Errorf("outer: %w", errors.Join(c.Dispatch(nil), errA, errB))
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], errA) || !errors.Is(onErrs[0], errB) {
			t.Fatalf("case 12/13 OnError = %v", onErrs)
		}

		// 14. Pure unsuppressed ErrInvalidInput (and nested pass-through) -> ledger 1, OnError 0.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error { return c.Dispatch(actInnerInvalid) }))
		if len(onErrs) != 0 || len(hc.win.errLedger.entries) != 1 {
			t.Fatalf("case 14 invalid pass-through: onErrs=%v ledger=%v", onErrs, hc.win.errLedger.entries)
		}

		// 15 & 16. Join(innerFail, persistErr) -> OnError 2; Join(invalid, innerFail) -> OnError 1.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error { return errors.Join(c.Dispatch(actInnerFail), persistErr) }))
		if len(onErrs) != 2 {
			t.Fatalf("case 15 OnError len = %d, want 2 (%v)", len(onErrs), onErrs)
		}
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error { return errors.Join(c.Dispatch(nil), c.Dispatch(actInnerFail)) }))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], innerFailErr) {
			t.Fatalf("case 16 OnError = %v", onErrs)
		}

		// 17. Uncomparable custom sliceErr (wrapped 2 layers), empty sliceMultiErr, nilUnwrapErr.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return errors.Join(fmt.Errorf("l1: %w", fmt.Errorf("l2: %w", dispatchSliceErr{"a", "b"})), sliceMultiErr{}, nilUnwrapErr{})
		}))
		if len(onErrs) != 1 {
			t.Fatalf("case 17 OnError = %v, want 1", onErrs)
		}

		// 18. Handler returning context.Canceled reports OnError == 1 across Dispatch, activateNode, and L4 binding.
		resetObs()
		_ = cx.Dispatch(actCancel)
		if len(onErrs) != 1 || !errors.Is(onErrs[0], context.Canceled) {
			t.Fatalf("case 18a Dispatch context.Canceled OnError = %v", onErrs)
		}
		resetObs()
		hc.win.input.activateNode(hc.win.pipeline.tree, hc.win.pipeline.tree.rootNode())
		if len(onErrs) != 1 || !errors.Is(onErrs[0], context.Canceled) {
			t.Fatalf("case 18b activateNode context.Canceled OnError = %v", onErrs)
		}
		resetObs()
		_ = app.BindKeys(Key("ctrl-j", actCancel))
		hc.win.sendKey(KeyEvent{Key: "j", Modifiers: ModifierControl})
		if len(onErrs) != 1 || !errors.Is(onErrs[0], context.Canceled) {
			t.Fatalf("case 18c L4 context.Canceled OnError = %v", onErrs)
		}

		// 19 & 20. Same-level siblings returning same sentinel + reusing stale foreign token (bare & wrapped).
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			_ = c.Dispatch(actInnerFail)
			_ = c.Dispatch(actInnerFail)
			return nil
		}))
		if len(onErrs) != 2 {
			t.Fatalf("case 19 sibling same sentinel OnError len = %d, want 2", len(onErrs))
		}
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error { return staleTokenErr }))
		_ = cx.Dispatch(actOuter.With(func(*Cx) error { return fmt.Errorf("wrap: %w", staleTokenErr) }))
		if len(onErrs) != 2 {
			t.Fatalf("case 20 stale foreign token reuse OnError len = %d, want 2", len(onErrs))
		}

		// 21. Handler closing window B on live App (top-level & cross-window nested) + pre-reject on closed window B
		// + handler closing App itself (reported==false, no token wrap).
		hcB1 := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 80, Root: Div()})
		hcB2 := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 80, Root: Div()})
		var closeTarget *headlessCore
		app.On(actCloseBAndFail.Handle(func(*Cx) error {
			closeTarget.Close()
			return persistErr
		}))
		resetObs()
		closeTarget = hcB1
		_ = (&Cx{app: app, win: hcB1.win}).Dispatch(actCloseBAndFail)
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 21a self-close window top-level OnError = %v", onErrs)
		}
		resetObs()
		closeTarget = hcB2
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return (&Cx{app: app, win: hcB2.win}).Dispatch(actCloseBAndFail)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], persistErr) {
			t.Fatalf("case 21b cross-window nested self-close OnError = %v", onErrs)
		}
		// Pre-reject on already-closed window B nested inside live window A -> single report via App token.
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(*Cx) error {
			return (&Cx{app: app, win: hcB1.win}).Dispatch(actInnerFail)
		}))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], context.Canceled) {
			t.Fatalf("case 21c cross-window nested closed-window pre-reject OnError = %v", onErrs)
		}

		// Dead App closes inside handler: reported == false -> 0 OnError and unmodified err.
		deadApp := NewApp()
		var deadErrs []error
		deadApp.OnError(func(err error) { deadErrs = append(deadErrs, err) })
		hcDead := newTestHeadless(t, corebridge.HeadlessConfig{App: deadApp, Width: 80, Height: 80, Root: Div()})
		deadApp.On(actCloseAppAndFail.Handle(func(*Cx) error {
			deadApp.closeApp()
			return persistErr
		}))
		gotDeadErr := (&Cx{app: deadApp, win: hcDead.win}).Dispatch(actCloseAppAndFail)
		if len(deadErrs) != 0 || any(gotDeadErr) != any(persistErr) {
			t.Fatalf("case 21d dead-app handler: errs=%v ret=%#v", deadErrs, gotDeadErr)
		}

		// 22. White-box mismatched Cx{app: liveB, win: deadAppWindowA} (Codex P2-7):
		// reportDispatchClassifiedError must fall back to liveB.recordAppError and return true.
		liveB := NewApp()
		var liveBErrs []error
		liveB.OnError(func(err error) { liveBErrs = append(liveBErrs, err) })
		mismatchedCx := &Cx{app: liveB, win: hcDead.win}
		_ = mismatchedCx.Dispatch(actInnerFail)
		if len(liveBErrs) != 1 || !errors.Is(liveBErrs[0], context.Canceled) {
			t.Fatalf("case 22 mismatched Cx top-level OnError = %v, want 1", liveBErrs)
		}
		hcLiveB := newTestHeadless(t, corebridge.HeadlessConfig{App: liveB, Width: 80, Height: 80, Root: Div()})
		liveB.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))
		liveBErrs = nil
		_ = (&Cx{app: liveB, win: hcLiveB.win}).Dispatch(actOuter.With(func(*Cx) error {
			return (&Cx{app: liveB, win: hcDead.win}).Dispatch(actInnerFail)
		}))
		if len(liveBErrs) != 1 || !errors.Is(liveBErrs[0], context.Canceled) {
			t.Fatalf("case 22 mismatched Cx nested OnError = %v, want 1", liveBErrs)
		}
		hcLiveB.Close()
		liveB.closeApp()

		// 23. Outer and nested Cx.Dispatch must return original error values unmodified
		// (never wrapped in an internal suppression shell), including wrapped and joined chains,
		// uncomparable custom error types, and nested OnError closing the App without reviving app.actions.
		resetObs()
		gotNestedFail := cx.Dispatch(actOuter.With(func(c *Cx) error { return c.Dispatch(actInnerFail) }))
		if len(onErrs) != 1 || !errors.Is(onErrs[0], innerFailErr) {
			t.Fatalf("case 23a nested fail OnError = %v, want [innerFailErr]", onErrs)
		}
		if any(gotNestedFail) != any(innerFailErr) {
			t.Fatalf("case 23a altered error identity: got %#v, want %#v", gotNestedFail, innerFailErr)
		}
		resetObs()
		gotDeepFail := cx.Dispatch(actOuter.With(func(c *Cx) error {
			return c.Dispatch(actOuter.With(func(c2 *Cx) error { return c2.Dispatch(actInnerFail) }))
		}))
		if len(onErrs) != 1 || any(gotDeepFail) != any(innerFailErr) {
			t.Fatalf("case 23b 3-level nested fail: onErrs=%v got=%#v", onErrs, gotDeepFail)
		}
		resetObs()
		gotNestedInv := cx.Dispatch(actOuter.With(func(c *Cx) error { return c.Dispatch(actInnerInvalid) }))
		if len(onErrs) != 0 || len(hc.win.errLedger.entries) != 1 {
			t.Fatalf("case 23c nested invalid: onErrs=%v ledger=%v", onErrs, hc.win.errLedger.entries)
		}
		if !errors.Is(gotNestedInv, ErrInvalidInput) || any(errors.Unwrap(gotNestedInv)) != any(ErrInvalidInput) {
			t.Fatalf("case 23c altered invalid error chain: got %#v", gotNestedInv)
		}
		// 23d. fmt.Errorf("wrap: %w", innerErr) preserves exact raw chain and does not double-report.
		resetObs()
		var wrappedInner error
		gotWrapped := cx.Dispatch(actOuter.With(func(c *Cx) error {
			wrappedInner = fmt.Errorf("wrap: %w", c.Dispatch(actInnerFail))
			return wrappedInner
		}))
		if len(onErrs) != 1 || any(onErrs[0]) != any(innerFailErr) {
			t.Fatalf("case 23d wrapped inner OnError = %v, want [innerFailErr]", onErrs)
		}
		if any(gotWrapped) != any(wrappedInner) || any(errors.Unwrap(gotWrapped)) != any(innerFailErr) {
			t.Fatalf("case 23d altered wrapped chain: got=%#v unwrap=%#v", gotWrapped, errors.Unwrap(gotWrapped))
		}
		// 23e. errors.Join(innerErr, otherErr) preserves exact joined error and reports only otherErr in outer.
		resetObs()
		var joinedInner error
		gotJoined := cx.Dispatch(actOuter.With(func(c *Cx) error {
			joinedInner = errors.Join(c.Dispatch(actInnerFail), persistErr)
			return joinedInner
		}))
		if len(onErrs) != 2 || any(onErrs[0]) != any(innerFailErr) || any(onErrs[1]) != any(persistErr) {
			t.Fatalf("case 23e joined inner OnError = %v, want [innerFailErr, persistErr]", onErrs)
		}
		if any(gotJoined) != any(joinedInner) {
			t.Fatalf("case 23e altered joined error identity: got=%#v want=%#v", gotJoined, joinedInner)
		}
		// 23f. Nested pruned multi-error records both err and reportErr so outer returning either never double-reports.
		resetObs()
		gotPrunedNested := cx.Dispatch(actOuter.With(func(c *Cx) error {
			return c.Dispatch(actOuter.With(func(c2 *Cx) error {
				return errors.Join(c2.Dispatch(actInnerFail), persistErr)
			}))
		}))
		if len(onErrs) != 2 || any(onErrs[0]) != any(innerFailErr) || any(onErrs[1]) != any(persistErr) {
			t.Fatalf("case 23f nested pruned multi OnError = %v, want [innerFailErr, persistErr]", onErrs)
		}
		if !errors.Is(gotPrunedNested, innerFailErr) || !errors.Is(gotPrunedNested, persistErr) {
			t.Fatalf("case 23f lost errors in returned join: %#v", gotPrunedNested)
		}
		// 23g. Uncomparable custom error types (direct slice error and value struct wrapping slice error)
		// deduplicate safely via reflect.DeepEqual without panicking, while distinct siblings still report.
		actSliceFail := NewAction("e.sliceFail", Mutate)
		app.On(actSliceFail.Handle(func(*Cx) error { return dispatchSliceErr{"a", "b"} }))
		resetObs()
		gotUncomp := cx.Dispatch(actOuter.With(func(c *Cx) error {
			return errors.Join(fmt.Errorf("wrap-slice: %w", c.Dispatch(actSliceFail)), dispatchSliceErr{"a", "c"})
		}))
		if len(onErrs) != 2 {
			t.Fatalf("case 23g uncomparable dedup OnError len = %d (%v), want 2", len(onErrs), onErrs)
		}
		if !reflect.DeepEqual(onErrs[0], dispatchSliceErr{"a", "b"}) || !reflect.DeepEqual(onErrs[1], dispatchSliceErr{"a", "c"}) {
			t.Fatalf("case 23g uncomparable OnError = %#v", onErrs)
		}
		if gotUncomp == nil {
			t.Fatal("case 23g expected non-nil joined uncomparable error")
		}
		actBoxSliceFail := NewAction("e.boxSliceFail", Mutate)
		app.On(actBoxSliceFail.Handle(func(*Cx) error { return validationWrapErr{cause: dispatchSliceErr{"x"}} }))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return fmt.Errorf("wrap-box: %w", c.Dispatch(actBoxSliceFail))
		}))
		if len(onErrs) != 0 || len(hc.win.errLedger.entries) != 1 {
			t.Fatalf("case 23g boxed uncomparable invalid: onErrs=%v ledger=%v", onErrs, hc.win.errLedger.entries)
		}
		// 23g-2. Non-nil func, struct-with-func, boxed-func-invalid, and NaN float errors match reflexively.
		fnErrA := funcErr(func() string { return "fn-a" })
		fnErrB := funcErr(func() string { return "fn-b" })
		actFuncFail := NewAction("e.funcFail", Mutate)
		app.On(actFuncFail.Handle(func(*Cx) error { return fnErrA }))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return c.Dispatch(actFuncFail)
		}))
		if len(onErrs) != 1 {
			t.Fatalf("case 23g funcErr direct passthrough OnError len = %d (%v), want 1", len(onErrs), onErrs)
		}
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return errors.Join(fmt.Errorf("wrap-fn: %w", c.Dispatch(actFuncFail)), fnErrB, funcErr(nil))
		}))
		if len(onErrs) != 2 || onErrs[0].Error() != "fn-a" || onErrs[1].Error() != "fn-b\nnil-func-err" {
			t.Fatalf("case 23g funcErr wrap + distinct siblings OnError = %v, want [fn-a, fn-b\\nnil-func-err]", onErrs)
		}

		noopA := func() { _ = 1 }
		noopB := func() { _ = 2 }
		actStructFuncFail := NewAction("e.structFuncFail", Mutate)
		app.On(actStructFuncFail.Handle(func(*Cx) error { return structFuncErr{msg: "sf", fn: noopA} }))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return errors.Join(
				fmt.Errorf("wrap-sf: %w", c.Dispatch(actStructFuncFail)),
				structFuncErr{msg: "sf", fn: noopB},
			)
		}))
		if len(onErrs) != 2 {
			t.Fatalf("case 23g structFuncErr dedup OnError len = %d (%v), want 2", len(onErrs), onErrs)
		}

		actBoxFuncFail := NewAction("e.boxFuncFail", Mutate)
		app.On(actBoxFuncFail.Handle(func(*Cx) error {
			return exportedValidationWrapErr{Cause: exportedBoxErr{Detail: noopA}}
		}))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return fmt.Errorf("wrap-box-fn: %w", c.Dispatch(actBoxFuncFail))
		}))
		if len(onErrs) != 0 || len(hc.win.errLedger.entries) != 1 {
			t.Fatalf("case 23g exportedValidationWrapErr{exportedBoxErr{func}} dedup: onErrs=%v ledger=%v", onErrs, hc.win.errLedger.entries)
		}

		actNaNFail := NewAction("e.nanFail", Mutate)
		app.On(actNaNFail.Handle(func(*Cx) error { return floatErr(math.NaN()) }))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return c.Dispatch(actNaNFail)
		}))
		if len(onErrs) != 1 {
			t.Fatalf("case 23g NaN floatErr direct passthrough OnError len = %d (%v), want 1", len(onErrs), onErrs)
		}
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return errors.Join(fmt.Errorf("wrap-nan: %w", c.Dispatch(actNaNFail)), floatErr(1.5))
		}))
		if len(onErrs) != 2 {
			t.Fatalf("case 23g NaN floatErr wrap + sibling OnError len = %d (%v), want 2", len(onErrs), onErrs)
		}

		actBoxNaNFail := NewAction("e.boxNaNFail", Mutate)
		app.On(actBoxNaNFail.Handle(func(*Cx) error { return boxErr{detail: floatErr(math.NaN())} }))
		resetObs()
		_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
			return fmt.Errorf("wrap-box-nan: %w", c.Dispatch(actBoxNaNFail))
		}))
		if len(onErrs) != 1 {
			t.Fatalf("case 23g boxed NaN floatErr OnError len = %d (%v), want 1", len(onErrs), onErrs)
		}
		// 23h. Closing App inside OnError during a nested dispatch must not revive app.actions.
		closeInOnErrApp := NewApp()
		closeInOnErrCount := 0
		closeInOnErrApp.OnError(func(error) {
			closeInOnErrCount++
			closeInOnErrApp.closeApp()
		})
		closeInOnErrApp.On(actInnerFail.Handle(func(*Cx) error { return innerFailErr }))
		closeInOnErrApp.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))
		hcCloseInOnErr := newTestHeadless(t, corebridge.HeadlessConfig{App: closeInOnErrApp, Width: 80, Height: 80, Root: Div()})
		gotCloseInOnErr := (&Cx{app: closeInOnErrApp, win: hcCloseInOnErr.win}).Dispatch(actOuter.With(func(c *Cx) error {
			return c.Dispatch(actInnerFail)
		}))
		if closeInOnErrCount != 1 || closeInOnErrApp.actions != nil || any(gotCloseInOnErr) != any(innerFailErr) {
			t.Fatalf("case 23h closeApp in nested OnError: count=%d actions=%v err=%#v", closeInOnErrCount, closeInOnErrApp.actions, gotCloseInOnErr)
		}
		hcCloseInOnErr.Close()
		// 23i. Top-level Dispatch on a fresh App with app.actions == nil leaves app.actions == nil.
		freshApp := NewApp()
		var freshErrs []error
		freshApp.OnError(func(err error) { freshErrs = append(freshErrs, err) })
		hcFresh := newTestHeadless(t, corebridge.HeadlessConfig{App: freshApp, Width: 80, Height: 80, Root: Div()})
		gotFresh := (&Cx{app: freshApp, win: hcFresh.win}).Dispatch(actInnerFail)
		if nh, ok := any(gotFresh).(ErrNoHandler); !ok || nh.Action != actInnerFail.Name() || len(freshErrs) != 1 || freshApp.actions != nil {
			t.Fatalf("case 23i fresh nil-actions Dispatch: err=%#v onErrs=%v actions=%v", gotFresh, freshErrs, freshApp.actions)
		}
		hcFresh.Close()
		freshApp.closeApp()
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

func TestOnErrorReentrantDispatchDoesNotLeakSuppressedActionErr(t *testing.T) {
	t.Parallel()
	outerFailErr := errors.New("outer-fail")
	reentFailErr := errors.New("reent-fail")
	reentInnerErr := errors.New("reent-inner-fail")

	actOuterTrigger := NewAction("oe.trigger", Mutate)
	actReentFail := NewAction("oe.reentFail", Mutate)
	actReentInner := NewAction("oe.reentInner", Mutate)
	actReentOuter := NewActionOf[func(*Cx) error]("oe.reentOuter", Mutate)

	app := NewApp()
	app.On(actOuterTrigger.Handle(func(*Cx) error { return outerFailErr }))
	app.On(actReentFail.Handle(func(*Cx) error { return reentFailErr }))
	app.On(actReentInner.Handle(func(*Cx) error { return reentInnerErr }))
	app.On(actReentOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

	hcLive := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 120, Height: 80, Root: Div()})
	defer hcLive.Close()
	hcClosed := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 80, Root: Div()})
	hcClosed.Close()

	liveCx := &Cx{app: app, win: hcLive.win}
	closedCx := &Cx{app: app, win: hcClosed.win}

	var onErrs []error
	var gotPlain, gotNested, gotClosed, gotSameSentinel error
	ranReentrant := false
	app.OnError(func(err error) {
		onErrs = append(onErrs, err)
		if ranReentrant {
			return
		}
		ranReentrant = true
		gotSameSentinel = liveCx.Dispatch(actOuterTrigger)
		gotPlain = liveCx.Dispatch(actReentFail)
		gotNested = liveCx.Dispatch(actReentOuter.With(func(c *Cx) error {
			return c.Dispatch(actReentInner)
		}))
		gotClosed = closedCx.Dispatch(actReentFail)
	})

	// Run inside a nested dispatch so app.actions is non-nil on entry to flushPendingOnErrors
	// AND verify OnError's dispatches neither suppress same-sentinel nor pollute the enclosing stack.
	gotTrigger := liveCx.Dispatch(actReentOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actOuterTrigger)
		return outerFailErr
	}))
	if any(gotTrigger) != any(outerFailErr) {
		t.Fatalf("outer trigger err = %#v, want %#v", gotTrigger, outerFailErr)
	}
	if any(gotSameSentinel) != any(outerFailErr) {
		t.Fatalf("OnError reentrant same-sentinel Dispatch altered err: %#v", gotSameSentinel)
	}
	if any(gotPlain) != any(reentFailErr) {
		t.Fatalf("OnError reentrant plain Dispatch altered err: %#v", gotPlain)
	}
	if any(gotNested) != any(reentInnerErr) {
		t.Fatalf("OnError reentrant nested Dispatch altered err: %#v", gotNested)
	}
	if !errors.Is(gotClosed, context.Canceled) || any(gotClosed) != any(context.Canceled) {
		t.Fatalf("OnError reentrant closed-window Dispatch altered err: %#v", gotClosed)
	}
	if len(onErrs) != 5 {
		t.Fatalf("OnError count = %d (%v), want 5", len(onErrs), onErrs)
	}
	if any(onErrs[0]) != any(outerFailErr) || any(onErrs[1]) != any(outerFailErr) || any(onErrs[2]) != any(reentFailErr) || any(onErrs[3]) != any(reentInnerErr) || any(onErrs[4]) != any(context.Canceled) {
		t.Fatalf("unexpected OnError sequence: %v", onErrs)
	}

	// Verify OnError isolation when outer dispatch also returns a sentinel that OnError dispatched independently:
	// OnError's reportedErrs must be truncated on scope exit so the outer dispatch still reports its own error.
	onErrs = nil
	ranIsolated := false
	app.OnError(func(err error) {
		onErrs = append(onErrs, err)
		if ranIsolated {
			return
		}
		ranIsolated = true
		_ = liveCx.Dispatch(actReentFail)
	})
	_ = liveCx.Dispatch(actReentOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actOuterTrigger)
		return reentFailErr
	}))
	if len(onErrs) != 3 || any(onErrs[0]) != any(outerFailErr) || any(onErrs[1]) != any(reentFailErr) || any(onErrs[2]) != any(reentFailErr) {
		t.Fatalf("OnError scope leaked into enclosing dispatch stack: onErrs=%v, want [outerFail, reentFail, reentFail]", onErrs)
	}
}

func TestRefActivateReentrantDispatchDoesNotLeakSuppressedActionErr(t *testing.T) {
	t.Parallel()

	outerFailErr := errors.New("ra-outer-fail")
	reentFailErr := errors.New("ra-reent-fail")
	reentInnerErr := errors.New("ra-reent-inner-fail")

	actOuterTrigger := NewAction("ra.outerTrigger", Mutate)
	actOuterInnerFail := NewAction("ra.outerInnerFail", Mutate)
	actReentFail := NewAction("ra.reentFail", Mutate)
	actReentInner := NewAction("ra.reentInner", Mutate)
	actReentOuter := NewActionOf[func(*Cx) error]("ra.reentOuter", Mutate)
	actUnbound := NewAction("ra.unbound", Mutate)

	app := NewApp()
	btnRef := NewRef()
	capRef := NewRef()
	keyRef := NewRef()
	showMount := NewState(false)
	hideOv := NewState(false)

	var gotPlain, gotNested, gotClosed, gotNoHandler error
	var semPlain, semNoHandler error
	var postPlain, postNoHandler error
	var mountPlain, mountNoHandler error
	var winRunPlain, winRunNoHandler error
	var clipPlain, clipNoHandler error
	var effPlain, effNoHandler error
	var lostPlain, lostNoHandler error
	var hiddenOvPlain, hiddenOvNoHandler error
	var winPostPlain, winPostNoHandler error
	var afterPlain, afterNoHandler error
	var keyPlain, keyNoHandler error
	var queuedSemPlain, queuedSemNoHandler error
	var capHandle CaptureHandle
	var effHandle EffectHandle
	var queuedSemPhase bool
	var liveCx, closedCx *Cx
	var hcLive *headlessCore

	unsubClip := app.OnClipboardChange(func(DataFormat) {
		clipPlain = liveCx.Dispatch(actReentFail)
		clipNoHandler = liveCx.Dispatch(actUnbound)
	})
	t.Cleanup(unsubClip)

	app.On(actOuterInnerFail.Handle(func(*Cx) error { return outerFailErr }))
	app.On(actReentFail.Handle(func(*Cx) error { return reentFailErr }))
	app.On(actReentInner.Handle(func(*Cx) error { return reentInnerErr }))
	app.On(actReentOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))
	app.On(actOuterTrigger.Handle(func(c *Cx) error {
		// Drain pre-queued DismissOnHidden via !needFrame Frame() path first so postEvents is clear.
		hcLive.Frame()
		btnRef.Activate(c)
		if !hcLive.win.performSemanticAction("sem-btn", "activate", "") {
			t.Error("expected performSemanticAction to execute synchronously")
		}
		app.post(func() {
			postPlain = liveCx.Dispatch(actReentFail)
			postNoHandler = liveCx.Dispatch(actUnbound)
		})
		app.drainPost()
		if !hcLive.win.Run(func(rcx *Cx) {
			winRunPlain = rcx.Dispatch(actReentFail)
			winRunNoHandler = rcx.Dispatch(actUnbound)
		}) {
			t.Error("expected Window.Run to execute synchronously")
		}
		if err := c.WriteClipboard(TextPackage("ambi-r7")); err != nil {
			t.Errorf("WriteClipboard failed: %v", err)
		}
		effHandle.Dispose()
		c.ReleasePointer(capHandle)
		if !hcLive.win.Post(func(pcx *Cx) {
			winPostPlain = pcx.Dispatch(actReentFail)
			winPostNoHandler = pcx.Dispatch(actUnbound)
		}) {
			t.Error("expected Window.Post to enqueue")
		}
		hcLive.Frame()
		c.After(0, func(tcx *Cx) {
			afterPlain = tcx.Dispatch(actReentFail)
			afterNoHandler = tcx.Dispatch(actUnbound)
		})
		hcLive.Frame()
		hcLive.win.sendKey(KeyEvent{Key: "x"})
		// Drain queued inputKindSemantic via drainPendingInputsAtSafeExit.
		queuedSemPhase = true
		hcLive.win.input.dispatchDepth++
		if hcLive.win.performSemanticAction("sem-btn", "activate", "") {
			t.Error("expected performSemanticAction under dispatchDepth>0 to enqueue")
		}
		hcLive.win.input.dispatchDepth--
		hcLive.win.drainPendingInputsAtSafeExit()
		queuedSemPhase = false
		showMount.Set(true)
		hcLive.Frame()
		return c.Dispatch(actOuterInnerFail)
	}))

	hcLive = newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  160,
		Height: 160,
		Root: Func(func(cx *Cx) Element {
			var mounted Element
			if showMount.Get(cx) {
				mounted = Mount(func(*InitContext) *mountHookComp {
					return &mountHookComp{
						onMount: func(mcx *Cx) {
							mountPlain = mcx.Dispatch(actReentFail)
							mountNoHandler = mcx.Dispatch(actUnbound)
						},
					}
				})
			}
			return Column(
				Div().ID("act-btn").Ref(btnRef).OnClick(func(ccx *Cx) {
					gotPlain = ccx.Dispatch(actReentFail)
					gotNested = ccx.Dispatch(actReentOuter.With(func(c *Cx) error {
						return c.Dispatch(actReentInner)
					}))
					gotClosed = closedCx.Dispatch(actReentFail)
					gotNoHandler = ccx.Dispatch(actUnbound)
				}).Style(NewStyle().Width(60).Height(20).Build()),
				WithSemantics(
					NewSemantics().Role(RoleButton).OnActivate(func(scx *Cx) {
						if queuedSemPhase {
							queuedSemPlain = scx.Dispatch(actReentFail)
							queuedSemNoHandler = scx.Dispatch(actUnbound)
							return
						}
						semPlain = scx.Dispatch(actReentFail)
						semNoHandler = scx.Dispatch(actUnbound)
					}).Build(),
					Div().ID("sem-btn").Style(NewStyle().Width(60).Height(20).Build()),
				),
				Div().Ref(capRef).Style(NewStyle().Width(60).Height(20).Build()).OnPointer(func(pcx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						capHandle = pcx.CapturePointer(capRef.NodeID(), ev.PointerID, func(lcx *Cx) {
							lostPlain = lcx.Dispatch(actReentFail)
							lostNoHandler = lcx.Dispatch(actUnbound)
						})
					}
					return true
				}),
				Div().Ref(keyRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).OnKeyDown(func(kcx *Cx, ev KeyEvent) bool {
					if ev.Key == "x" {
						keyPlain = kcx.Dispatch(actReentFail)
						keyNoHandler = kcx.Dispatch(actUnbound)
						return true
					}
					return false
				}),
				Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss: func(dcx *Cx) {
							hiddenOvPlain = dcx.Dispatch(actReentFail)
							hiddenOvNoHandler = dcx.Dispatch(actUnbound)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						},
					}),
				).Style(NewStyle().Width(60).Height(20).Hidden(hideOv.Get(cx)).Build()),
				Mount(func(ic *InitContext) *mountHookComp {
					effHandle = Effect(ic, func(*Cx) func() {
						return func() {
							effPlain = liveCx.Dispatch(actReentFail)
							effNoHandler = liveCx.Dispatch(actUnbound)
						}
					})
					return &mountHookComp{}
				}),
				mounted,
			)
		}),
	})
	t.Cleanup(hcLive.Close)

	hcClosed := newTestHeadless(t, corebridge.HeadlessConfig{App: app, Width: 80, Height: 80, Root: Div()})
	hcClosed.Close()

	liveCx = &Cx{app: app, win: hcLive.win}
	closedCx = &Cx{app: app, win: hcClosed.win}

	// Prepare pointer capture, focused key target, disposable effect, and queued !needFrame DismissOnHidden.
	capNode := hcLive.win.pipeline.tree.arena.resolve(capRef.NodeID())
	capPt := Point{X: capNode.bounds.X + capNode.bounds.Width/2, Y: capNode.bounds.Y + capNode.bounds.Height/2}
	hcLive.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: capPt})
	if !capHandle.Valid() {
		t.Fatal("expected valid CaptureHandle before ReleasePointer test")
	}
	keyRef.Focus(liveCx)
	hcLive.Settle()
	hcLive.win.input.dispatchDepth++
	hideOv.Set(true)
	hcLive.Frame()
	hcLive.win.input.dispatchDepth--
	if hcLive.win.pipeline.hasFrameWork() || !hcLive.win.pipeline.lifecycle.hasPostEvents() {
		t.Fatalf("expected !needFrame with queued DismissOnHidden postEvent: frameWork=%v postEvents=%v",
			hcLive.win.pipeline.hasFrameWork(), hcLive.win.pipeline.lifecycle.hasPostEvents())
	}

	var onErrs []error
	app.OnError(func(err error) {
		onErrs = append(onErrs, err)
	})

	gotTrigger := liveCx.Dispatch(actOuterTrigger)
	if any(gotTrigger) != any(outerFailErr) {
		t.Fatalf("outer trigger err = %#v, want %#v", gotTrigger, outerFailErr)
	}

	checkPlain := func(label string, err error) {
		t.Helper()
		if any(err) != any(reentFailErr) {
			t.Fatalf("%s plain Dispatch altered err identity: %#v", label, err)
		}
	}
	checkNoHandler := func(label string, err error) {
		t.Helper()
		nh, ok := any(err).(ErrNoHandler)
		if !ok || nh.Action != actUnbound.Name() {
			t.Fatalf("%s ErrNoHandler type assertion failed: got %#v", label, err)
		}
	}

	checkPlain("Ref.Activate", gotPlain)
	if any(gotNested) != any(reentInnerErr) {
		t.Fatalf("Ref.Activate nested Dispatch altered err identity: %#v", gotNested)
	}
	if any(gotClosed) != any(context.Canceled) {
		t.Fatalf("Ref.Activate closed-window Dispatch altered err identity: %#v", gotClosed)
	}
	checkNoHandler("Ref.Activate", gotNoHandler)

	checkPlain("performSemanticAction", semPlain)
	checkNoHandler("performSemanticAction", semNoHandler)
	checkPlain("drainPost", postPlain)
	checkNoHandler("drainPost", postNoHandler)
	checkPlain("Window.Run", winRunPlain)
	checkNoHandler("Window.Run", winRunNoHandler)
	checkPlain("OnClipboardChange", clipPlain)
	checkNoHandler("OnClipboardChange", clipNoHandler)
	checkPlain("EffectHandle.Dispose", effPlain)
	checkNoHandler("EffectHandle.Dispose", effNoHandler)
	checkPlain("ReleasePointer.onLost", lostPlain)
	checkNoHandler("ReleasePointer.onLost", lostNoHandler)
	checkPlain("DismissOnHidden(!needFrame)", hiddenOvPlain)
	checkNoHandler("DismissOnHidden(!needFrame)", hiddenOvNoHandler)
	checkPlain("Window.Post+Frame", winPostPlain)
	checkNoHandler("Window.Post+Frame", winPostNoHandler)
	checkPlain("Cx.After+Frame", afterPlain)
	checkNoHandler("Cx.After+Frame", afterNoHandler)
	checkPlain("SendKey", keyPlain)
	checkNoHandler("SendKey", keyNoHandler)
	checkPlain("drainPendingInputs(semantic)", queuedSemPlain)
	checkNoHandler("drainPendingInputs(semantic)", queuedSemNoHandler)
	checkPlain("drainCommitLifecycle", mountPlain)
	checkNoHandler("drainCommitLifecycle", mountNoHandler)

	// 4 (Ref.Activate) + 12*2 (all sync void callbacks) + 1 outer deduplicated = 29.
	if len(onErrs) != 29 {
		t.Fatalf("OnError count = %d (%v), want 29", len(onErrs), onErrs)
	}
	if any(onErrs[len(onErrs)-1]) != any(outerFailErr) {
		t.Fatalf("last OnError = %v, want outerFailErr", onErrs[len(onErrs)-1])
	}

	t.Run("same_sentinel_and_same_value_isolation_all_void_callbacks", func(t *testing.T) {
		t.Parallel()

		sameSentinel := errors.New("ra-same-sentinel")
		sameSlice := dispatchSliceErr{"a"}

		actOuter := NewActionOf[func(*Cx) error]("ra.sameOuter", Mutate)
		actFailSentinel := NewAction("ra.sameSentinel", Mutate)
		actFailInvalid := NewAction("ra.sameInvalid", Mutate)
		actFailSlice := NewAction("ra.sameSlice", Mutate)
		actSameUnbound := NewAction("ra.sameUnbound", Mutate)
		actVoidBtn := NewAction("ra.sameVoidBtn", Mutate)
		actVoidL4 := NewAction("ra.sameVoidL4", Mutate)

		type errVariant struct {
			name        string
			isInvalid   bool
			voidFire    func(c *Cx, closedC *Cx)
			outerReturn func(wrap bool) error
		}
		variants := []errVariant{
			{
				name: "sentinel",
				voidFire: func(c *Cx, _ *Cx) {
					_ = c.Dispatch(actFailSentinel)
				},
				outerReturn: func(wrap bool) error {
					if wrap {
						return fmt.Errorf("outer-wrap: %w", sameSentinel)
					}
					return sameSentinel
				},
			},
			{
				name: "ErrNoHandler",
				voidFire: func(c *Cx, _ *Cx) {
					_ = c.Dispatch(actSameUnbound)
				},
				outerReturn: func(wrap bool) error {
					err := ErrNoHandler{Action: actSameUnbound.Name()}
					if wrap {
						return fmt.Errorf("outer-wrap: %w", err)
					}
					return err
				},
			},
			{
				name: "context.Canceled",
				voidFire: func(_ *Cx, closedC *Cx) {
					_ = closedC.Dispatch(actFailSentinel)
				},
				outerReturn: func(wrap bool) error {
					if wrap {
						return fmt.Errorf("outer-wrap: %w", context.Canceled)
					}
					return context.Canceled
				},
			},
			{
				name:      "ErrInvalidInput",
				isInvalid: true,
				voidFire: func(c *Cx, _ *Cx) {
					_ = c.Dispatch(actFailInvalid)
				},
				outerReturn: func(wrap bool) error {
					if wrap {
						return fmt.Errorf("outer-wrap: %w", ErrInvalidInput)
					}
					return ErrInvalidInput
				},
			},
			{
				name: "same_value_slice_err",
				voidFire: func(c *Cx, _ *Cx) {
					_ = c.Dispatch(actFailSlice)
				},
				outerReturn: func(wrap bool) error {
					if wrap {
						return fmt.Errorf("outer-wrap: %w", sameSlice)
					}
					return sameSlice
				},
			},
		}

		for _, v := range variants {
			for _, wrapOuter := range []bool{false, true} {
				subName := v.name
				if wrapOuter {
					subName += "_wrapped"
				}
				t.Run(subName, func(t *testing.T) {
					t.Parallel()
					subApp := NewApp()
					if err := subApp.BindKeys(Key("z", actVoidL4)); err != nil {
						t.Fatalf("BindKeys failed: %v", err)
					}

					var curFire func(c *Cx)
					var liveC, closedC *Cx
					var hc *headlessCore
					var capH CaptureHandle
					var effH EffectHandle
					var edState = NewTextFieldState("line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10")
					var edCbArmed bool
					var voidBtnErr error
					switch v.name {
					case "sentinel":
						voidBtnErr = sameSentinel
					case "ErrNoHandler":
						voidBtnErr = ErrNoHandler{Action: actSameUnbound.Name()}
					case "context.Canceled":
						voidBtnErr = context.Canceled
					case "ErrInvalidInput":
						voidBtnErr = ErrInvalidInput
					case "same_value_slice_err":
						voidBtnErr = sameSlice
					}

					fired := make(map[string]int, 17)
					fireNamed := func(tag string, c *Cx) {
						fired[tag]++
						if curFire != nil {
							curFire(c)
						}
					}
					subApp.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))
					subApp.On(actFailSentinel.Handle(func(*Cx) error { return sameSentinel }))
					subApp.On(actFailInvalid.Handle(func(*Cx) error { return ErrInvalidInput }))
					subApp.On(actFailSlice.Handle(func(*Cx) error { return sameSlice }))
					subApp.On(actVoidBtn.Handle(func(*Cx) error { fired["activateAction"]++; return voidBtnErr }))
					subApp.On(actVoidL4.Handle(func(*Cx) error { fired["keyL4"]++; return voidBtnErr }))

					actBtnRef := NewRef()
					capBtnRef := NewRef()
					keyBtnRef := NewRef()
					edRef := NewRef()
					showMnt := NewState(false)
					hideO := NewState(false)

					unsub := subApp.OnClipboardChange(func(DataFormat) {
						if curFire != nil {
							fireNamed("clipboardChange", liveC)
						}
					})
					defer unsub()

					hc = newTestHeadless(t, corebridge.HeadlessConfig{
						App:         subApp,
						Width:       160,
						Height:      200,
						ManualClock: true,
						Root: Func(func(cx *Cx) Element {
							var mnt Element
							if showMnt.Get(cx) {
								mnt = Mount(func(*InitContext) *mountHookComp {
									return &mountHookComp{onMount: func(mcx *Cx) {
										if curFire != nil {
											fireNamed("onMount", mcx)
										}
									}}
								})
							}
							return Column(
								Div().Ref(actBtnRef).Action(actVoidBtn).OnClick(func(ccx *Cx) {
									if curFire != nil {
										fireNamed("activateOnClick", ccx)
									}
								}).Style(NewStyle().Width(60).Height(20).Build()),
								WithSemantics(
									NewSemantics().Role(RoleButton).OnActivate(func(scx *Cx) {
										if curFire != nil {
											fireNamed("semActivate", scx)
										}
									}).Build(),
									Div().ID("same-sem-btn").Style(NewStyle().Width(60).Height(20).Build()),
								),
								Div().Ref(capBtnRef).Style(NewStyle().Width(60).Height(20).Build()).OnPointer(func(pcx *Cx, ev PointerEvent) bool {
									if ev.Phase == PointerDown {
										capH = pcx.CapturePointer(capBtnRef.NodeID(), ev.PointerID, func(lcx *Cx) {
											if curFire != nil {
												fireNamed("captureLost", lcx)
											}
										})
									}
									return true
								}),
								Div().Ref(keyBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()).OnKeyDown(func(kcx *Cx, ev KeyEvent) bool {
									if ev.Key == "x" {
										if curFire != nil {
											fireNamed("keyDown", kcx)
										}
										return true
									}
									return false
								}),
								EditableText(EditableTextSpec{
									State:      edState,
									LineLimits: MultiLine(2, 3),
									OnSelectionChange: func(ecx *Cx, _ TextSelection) {
										if edCbArmed && fired["edgeScroll"] == 0 && curFire != nil {
											fireNamed("edgeScroll", ecx)
										}
									},
								}).Ref(edRef).Style(NewStyle().Width(100).Height(40).Build()),
								Div(
									Overlay(OverlaySpec{
										Position:        &Point{X: 10, Y: 10},
										DismissOnHidden: true,
										OnDismiss: func(dcx *Cx) {
											if curFire != nil {
												fireNamed("onDismiss", dcx)
											}
										},
										Content: func(*Cx) Element {
											return Div().Style(NewStyle().Width(20).Height(20).Build())
										},
									}),
								).Style(NewStyle().Width(60).Height(20).Hidden(hideO.Get(cx)).Build()),
								Mount(func(ic *InitContext) *mountHookComp {
									effH = Effect(ic, func(*Cx) func() {
										return func() {
											if curFire != nil {
												fireNamed("effectDispose", liveC)
											}
										}
									})
									return &mountHookComp{}
								}),
								mnt,
							)
						}),
					})
					defer hc.Close()

					hcCl := newTestHeadless(t, corebridge.HeadlessConfig{App: subApp, Width: 60, Height: 60, Root: Div()})
					hcCl.Close()
					liveC = &Cx{app: subApp, win: hc.win}
					closedC = &Cx{app: subApp, win: hcCl.win}

					// Set up capture, focus, editable drag, and queued DismissOnHidden.
					capN := hc.win.pipeline.tree.arena.resolve(capBtnRef.NodeID())
					capPos := Point{X: capN.bounds.X + 5, Y: capN.bounds.Y + 5}
					hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: capPos})
					keyBtnRef.Focus(liveC)
					hc.Settle()
					hc.win.input.dispatchDepth++
					hideO.Set(true)
					hc.Frame()
					hc.win.input.dispatchDepth--

					onErrCount := 0
					onErrReentered := false
					subApp.OnError(func(error) {
						onErrCount++
						if !onErrReentered && curFire != nil {
							onErrReentered = true
							fireNamed("onError", liveC)
						}
					})
					hc.win.errLedger.reset()

					curFire = func(c *Cx) { v.voidFire(c, closedC) }
					beforeOuterOnErr := 0
					beforeOuterLedger := 0
					_ = liveC.Dispatch(actOuter.With(func(c *Cx) error {
						hc.Frame()                                                   // 1. DismissOnHidden via drainPostEvents
						actBtnRef.Activate(c)                                        // 2+3. Ref.Activate OnClick + Action (activateNodeCore)
						hc.win.performSemanticAction("same-sem-btn", "activate", "") // 4. performSemanticAction
						subApp.post(func() { fireNamed("drainPost", liveC) })
						subApp.drainPost()                                        // 5. drainPost
						hc.win.Run(func(rcx *Cx) { fireNamed("windowRun", rcx) }) // 6. Window.Run
						_ = c.WriteClipboard(TextPackage("same-r8"))              // 7. OnClipboardChange
						effH.Dispose()                                            // 8. EffectHandle.Dispose
						c.ReleasePointer(capH)                                    // 9. ReleasePointer.onLost
						sendEditMouseUp(hc, capPos)
						hc.win.Post(func(pcx *Cx) { fireNamed("windowPost", pcx) })
						hc.Frame() // 10. Window.Post+Frame
						c.After(0, func(tcx *Cx) { fireNamed("cxAfter", tcx) })
						hc.Frame() // 11. Cx.After+Frame
						// 12. M1.5-text-2a editable edge-scroll timer tick
						edN := hc.win.pipeline.tree.arena.resolve(edRef.NodeID())
						edStart := Point{X: edN.bounds.X + 5, Y: edN.bounds.Y + 5}
						edBelow := Point{X: edN.bounds.X + 5, Y: edN.bounds.Y + edN.bounds.Height + 40}
						sendEditMouseDown(hc, edStart, ModifierNone, 1)
						sendEditMouseMove(hc, edBelow)
						if !hc.win.timers.hasInternalTimer(internalTimerEdgeScroll, editableEdgeScrollTimerKey) {
							t.Fatalf("edge-scroll timer not armed: edBounds=%+v scrollable=%v sc=%+v drag=%+v",
								edN.bounds, edN.flags&flagScrollable != 0, edN.scrollCold(), hc.win.input.editable.drag)
						}
						edCbArmed = true
						hc.Advance(160 * time.Millisecond)
						hc.Frame()
						edCbArmed = false
						sendEditMouseUp(hc, edBelow)
						keyBtnRef.Focus(c)
						hc.Frame()
						hc.win.sendKey(KeyEvent{Key: "x"}) // 13. sendKey OnKeyDown
						hc.win.sendKey(KeyEvent{Key: "z"}) // 14. sendKey L4 binding (dispatchKeyL4Bindings)
						hc.win.input.dispatchDepth++
						hc.win.performSemanticAction("same-sem-btn", "activate", "")
						hc.win.input.dispatchDepth--
						hc.win.drainPendingInputsAtSafeExit() // 15. drainPendingInputsAtSafeExit
						showMnt.Set(true)
						hc.Frame() // 16. drainCommitLifecycle (OnMount)
						beforeOuterOnErr = onErrCount
						beforeOuterLedger = len(hc.win.errLedger.entries)
						return v.outerReturn(wrapOuter)
					}))
					wantTags := []string{
						"onDismiss", "activateOnClick", "activateAction", "semActivate",
						"drainPost", "windowRun", "clipboardChange", "effectDispose",
						"captureLost", "windowPost", "cxAfter", "edgeScroll",
						"keyDown", "keyL4", "onMount",
					}
					for _, tag := range wantTags {
						if fired[tag] == 0 {
							t.Fatalf("void callback %q did not fire (fired=%v)", tag, fired)
						}
					}
					if fired["semActivate"] < 2 {
						t.Fatalf("expected semActivate >= 2 (direct + drainPendingInputsAtSafeExit), got %d (fired=%v)", fired["semActivate"], fired)
					}
					if !v.isInvalid && fired["onError"] == 0 {
						t.Fatalf("reentrant OnError did not fire (fired=%v)", fired)
					}
					if v.isInvalid {
						if onErrCount != 0 {
							t.Fatalf("ErrInvalidInput must not trigger OnError, got %d", onErrCount)
						}
						if beforeOuterLedger < 16 {
							t.Fatalf("expected all >=16 void callbacks to record ErrInvalidInput, got %d", beforeOuterLedger)
						}
						if len(hc.win.errLedger.entries) != beforeOuterLedger+1 {
							t.Fatalf("outer ErrInvalidInput suppressed by void callbacks: before=%d after=%d", beforeOuterLedger, len(hc.win.errLedger.entries))
						}
						return
					}
					// 16 void callbacks + 1 reentrant OnError callback = >=17 before outer returns.
					if beforeOuterOnErr < 17 {
						t.Fatalf("expected >=17 void/OnError dispatches before outer return, got %d", beforeOuterOnErr)
					}
					if onErrCount != beforeOuterOnErr+1 {
						t.Fatalf("outer return suppressed by isolated void callbacks: before=%d after=%d", beforeOuterOnErr, onErrCount)
					}
					if len(hc.win.errLedger.entries) != beforeOuterLedger+1 {
						t.Fatalf("outer errLedger entry suppressed: before=%d after=%d", beforeOuterLedger, len(hc.win.errLedger.entries))
					}
				})
			}
		}
	})

	t.Run("nil_actions_OnError_single_dispatch_and_3level_nested_dedup", func(t *testing.T) {
		t.Parallel()
		// 1. Fresh App with app.actions == nil: single Cx.Dispatch inside OnError must NOT allocate app.actions.
		freshApp := NewApp()
		actMissing := NewAction("r8.missing", Mutate)
		var seen []error
		reentered := false
		hcFresh := newTestHeadless(t, corebridge.HeadlessConfig{App: freshApp, Width: 80, Height: 80, Root: Div()})
		defer hcFresh.Close()
		freshCx := &Cx{app: freshApp, win: hcFresh.win}
		freshApp.OnError(func(err error) {
			seen = append(seen, err)
			if !reentered {
				reentered = true
				_ = freshCx.Dispatch(actMissing)
			}
		})
		_ = freshCx.Dispatch(actMissing)
		if len(seen) != 2 {
			t.Fatalf("OnError reentrant single dispatch count = %d (%v), want 2", len(seen), seen)
		}
		if freshApp.actions != nil {
			t.Fatal("single Cx.Dispatch inside OnError allocated app.actions unexpectedly")
		}

		// 2. 3-level nested direct Cx.Dispatch return chain (node -> app -> node) deduplicates
		// even when an isolated void callback runs between L2 returning and L1 returning.
		nestApp := NewApp()
		leafErr := errors.New("r8-3level-leaf")
		voidErr := errors.New("r8-3level-void")
		actL1 := NewAction("r8.l1", Mutate)
		actL2 := NewAction("r8.l2", Mutate)
		actL3 := NewAction("r8.l3", Mutate)
		actVoid := NewAction("r8.void", Mutate)
		nodeRef := NewRef()
		var nestErrs []error
		nestApp.OnError(func(err error) { nestErrs = append(nestErrs, err) })
		nestApp.On(actL2.Handle(func(c *Cx) error {
			return fmt.Errorf("l2: %w", c.Dispatch(actL3))
		}))
		nestApp.On(actVoid.Handle(func(*Cx) error { return voidErr }))
		hcNest := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    nestApp,
			Width:  100,
			Height: 100,
			Root: Div().Ref(nodeRef).
				On(actL1.Handle(func(c *Cx) error {
					err := c.Dispatch(actL2)
					// Interleaved void callback must NOT wipe L2/L3's recorded error from L1's scope.
					c.win.Run(func(rcx *Cx) { _ = rcx.Dispatch(actVoid) })
					return fmt.Errorf("l1: %w", err)
				})).
				On(actL3.Handle(func(*Cx) error { return leafErr })).
				Style(NewStyle().Width(80).Height(80).Build()),
		})
		defer hcNest.Close()
		nCx := &Cx{app: nestApp, win: hcNest.win, nodeID: nodeRef.NodeID()}
		got := nCx.Dispatch(actL1)
		if !errors.Is(got, leafErr) {
			t.Fatalf("3-level nested dispatch err = %v, want wraps leafErr", got)
		}
		if len(nestErrs) != 2 || any(nestErrs[0]) != any(leafErr) || any(nestErrs[1]) != any(voidErr) {
			t.Fatalf("3-level nested + interleaved void OnError = %v, want [leafErr, voidErr]", nestErrs)
		}
	})
}

func TestErrorValuesEqualKindsAndCycles(t *testing.T) {
	t.Parallel()

	eq := func(a, b any) bool {
		return errorValuesEqual(makeAddressableValue(reflect.ValueOf(a)), makeAddressableValue(reflect.ValueOf(b)))
	}

	// makeAddressableValue handles invalid, already-addressable, and unexported values without panicking.
	if got := makeAddressableValue(reflect.Value{}); got.IsValid() {
		t.Fatal("makeAddressableValue(invalid) must remain invalid")
	}
	addrTarget := 42
	addrVal := reflect.ValueOf(&addrTarget).Elem()
	if got := makeAddressableValue(addrVal); !got.CanAddr() || got.UnsafeAddr() != addrVal.UnsafeAddr() {
		t.Fatal("makeAddressableValue on addressable value must return it unchanged")
	}

	// Invalid / Kind mismatch / Type mismatch.
	if !errorValuesEqual(reflect.Value{}, reflect.Value{}) {
		t.Fatal("Invalid == Invalid must be true")
	}
	if errorValuesEqual(reflect.Value{}, reflect.ValueOf(1)) {
		t.Fatal("Invalid == int must be false")
	}
	type namedIntA int
	type namedIntB int
	if eq(namedIntA(1), namedIntB(1)) {
		t.Fatal("distinct named int types must not be equal")
	}

	// Scalars: Bool, Int, Uint, Float, Complex, String, Chan, UnsafePointer, Func.
	if !eq(true, true) || eq(true, false) {
		t.Fatal("Bool mismatch")
	}
	if !eq(int(-7), int(-7)) || eq(int(-7), int(7)) {
		t.Fatal("Int mismatch")
	}
	if !eq(uint(9), uint(9)) || eq(uint(9), uint(10)) {
		t.Fatal("Uint mismatch")
	}
	if !eq(float64(math.NaN()), float64(math.NaN())) || eq(float32(1), float32(2)) {
		t.Fatal("Float mismatch")
	}
	if !eq(complex(math.NaN(), 2), complex(math.NaN(), 2)) || eq(complex(1, 2), complex(1, 3)) {
		t.Fatal("Complex mismatch")
	}
	if !eq("abc", "abc") || eq("abc", "def") {
		t.Fatal("String mismatch")
	}
	ch1, ch2 := make(chan int), make(chan int)
	if !eq(ch1, ch1) || eq(ch1, ch2) {
		t.Fatal("Chan mismatch")
	}
	x1, x2 := 1, 2
	if !eq(unsafe.Pointer(&x1), unsafe.Pointer(&x1)) || eq(unsafe.Pointer(&x1), unsafe.Pointer(&x2)) {
		t.Fatal("UnsafePointer mismatch")
	}
	makeCapture := func(tag string) func() string {
		return func() string { return tag }
	}
	fnA := makeCapture("A")
	fnB := makeCapture("B")
	if !eq((func() string)(nil), (func() string)(nil)) || eq((func() string)(nil), fnA) || !eq(fnA, fnA) || eq(fnA, fnB) {
		t.Fatal("Func mismatch")
	}

	// Interface fields: both exported and unexported addressable interface fields boxing a closure compare real funcval.
	type expIfaceBox struct{ V any }
	if !eq(expIfaceBox{}, expIfaceBox{}) || eq(expIfaceBox{}, expIfaceBox{V: 1}) || !eq(expIfaceBox{V: fnA}, expIfaceBox{V: fnA}) || eq(expIfaceBox{V: fnA}, expIfaceBox{V: fnB}) || eq(expIfaceBox{V: 1}, expIfaceBox{V: 2}) {
		t.Fatal("Exported interface mismatch")
	}
	type unexpIfaceBox struct{ v any }
	if !eq(unexpIfaceBox{}, unexpIfaceBox{}) || !eq(unexpIfaceBox{v: fnA}, unexpIfaceBox{v: fnA}) || eq(unexpIfaceBox{v: fnA}, unexpIfaceBox{v: fnB}) {
		t.Fatal("Unexported addressable interface func identity mismatch")
	}
	// Non-addressable unexported interface field falls back conservatively without panicking.
	nonAddrUnexp := reflect.ValueOf(unexpIfaceBox{v: fnA}).Field(0)
	if errorValuesEqual(nonAddrUnexp, nonAddrUnexp) {
		t.Fatal("Non-addressable unexported interface func fallback should remain false")
	}
	// Reflexive errMatchesRecorded deduplication on value-type error with unexported error/any field holding a closure.
	unexpFuncErrA := unexpIfaceFuncErr{payload: fnA}
	unexpFuncErrB := unexpIfaceFuncErr{payload: fnB}
	if !errMatchesRecorded(unexpFuncErrA, []error{unexpFuncErrA}) {
		t.Fatal("errMatchesRecorded failed reflexive match for unexported interface field boxing closure")
	}
	if errMatchesRecorded(unexpFuncErrA, []error{unexpFuncErrB}) {
		t.Fatal("errMatchesRecorded falsely matched distinct closures in unexported interface field")
	}

	// Pointer + cyclic pointer (shallow identity, acyclic by construction).
	type ptrCycle struct {
		val  int
		next *ptrCycle
	}
	p1 := &ptrCycle{val: 5}
	p1.next = p1
	p2 := &ptrCycle{val: 5}
	p2.next = p2
	if !eq((*ptrCycle)(nil), (*ptrCycle)(nil)) || eq((*ptrCycle)(nil), p1) || !eq(p1, p1) || eq(p1, p2) {
		t.Fatal("Pointer/cycle mismatch")
	}

	// Array & Struct.
	if !eq([2]float64{math.NaN(), 1}, [2]float64{math.NaN(), 1}) || eq([2]int{1, 2}, [2]int{1, 3}) {
		t.Fatal("Array mismatch")
	}
	if !eq(struct{ a int }{1}, struct{ a int }{1}) || eq(struct{ a int }{1}, struct{ a int }{2}) {
		t.Fatal("Struct mismatch")
	}

	// Slice + cyclic slice (shallow header identity: nil/len/cap/data pointer).
	sEmpty := []int{}
	sNil := []int(nil)
	if eq(sNil, sEmpty) || !eq(sNil, sNil) || !eq(sEmpty, []int{}) {
		t.Fatal("Slice mismatch")
	}
	s1 := []int{1, 2, 3}
	s2 := []int{1, 2, 3}
	if !eq(s1, s1) || eq(s1, s2) || eq(s1[:1], s1[:2]) || eq(s1[:1:1], s1[:1:2]) {
		t.Fatal("Slice equal mismatch")
	}
	cycS1 := make([]any, 1)
	cycS1[0] = cycS1
	cycS2 := make([]any, 1)
	cycS2[0] = cycS2
	if !eq(cycS1, cycS1) || eq(cycS1, cycS2) {
		t.Fatal("Cyclic slice mismatch")
	}

	// Map + cyclic map (shallow pointer identity).
	mEmpty := map[string]int{}
	mNil := map[string]int(nil)
	if eq(mNil, mEmpty) || !eq(mNil, mNil) || !eq(mEmpty, mEmpty) || eq(mEmpty, map[string]int{}) {
		t.Fatal("Map mismatch")
	}
	m1 := map[string]int{"a": 1}
	if !eq(m1, m1) || eq(m1, map[string]int{"a": 1}) {
		t.Fatal("Map equal mismatch")
	}
	cycM1 := map[string]any{}
	cycM1["self"] = cycM1
	cycM2 := map[string]any{}
	cycM2["self"] = cycM2
	if !eq(cycM1, cycM1) || eq(cycM1, cycM2) {
		t.Fatal("Cyclic map mismatch")
	}
}

type wrappedShallowErr struct {
	cause error
}

func (e wrappedShallowErr) Error() string { return "wrapped:" + e.cause.Error() }

type sliceViewErr struct {
	view []int
	full []int
}

func (e sliceViewErr) Error() string { return fmt.Sprintf("sliceView:%d/%d", len(e.view), len(e.full)) }

type cyclicPtrErr struct {
	msg  string
	next *cyclicPtrErr
}

func (e *cyclicPtrErr) Error() string { return e.msg }

type structSliceErr struct {
	items []int
}

func (e structSliceErr) Error() string { return fmt.Sprintf("items:%d", len(e.items)) }

func TestActionErrorDedupShallowIdentityNoFalseSuppression(t *testing.T) {
	t.Parallel()

	app := NewApp()
	var onErrs []error
	app.OnError(func(err error) { onErrs = append(onErrs, err) })

	actInner := NewActionOf[func() error]("shallow.inner", Mutate)
	actOuter := NewActionOf[func(*Cx) error]("shallow.outer", Mutate)
	app.On(actInner.Handle(func(_ *Cx, fn func() error) error { return fn() }))
	app.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

	nodeRef := NewRef()
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  100,
		Height: 100,
		Root:   Div().Ref(nodeRef).Style(NewStyle().Width(80).Height(80).Build()),
	})
	defer hc.Close()
	cx := &Cx{app: app, win: hc.win, nodeID: nodeRef.NodeID()}
	resetObs := func() {
		onErrs = nil
		hc.win.errLedger.entries = nil
	}

	// 1. Same-literal closures capturing "A" vs "B" must NOT suppress each other; exact same closure DOES dedup.
	makeClosure := func(tag string) funcErr {
		return func() string { return tag }
	}
	clA := makeClosure("A")
	clB := makeClosure("B")
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actInner.With(func() error { return clA }))
		return clB
	}))
	if len(onErrs) != 2 || onErrs[0].Error() != "A" || onErrs[1].Error() != "B" {
		t.Fatalf("same-literal closures A vs B OnError = %v, want [A B]", onErrs)
	}
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		return fmt.Errorf("wrap-same-closure: %w", c.Dispatch(actInner.With(func() error { return clA })))
	}))
	if len(onErrs) != 1 || onErrs[0].Error() != "A" {
		t.Fatalf("same closure passthrough OnError = %v, want [A]", onErrs)
	}

	// 2. Two distinct wrappedShallowErr{cause: errors.New("boom")} instances must NOT suppress each other.
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actInner.With(func() error { return wrappedShallowErr{cause: errors.New("boom")} }))
		return wrappedShallowErr{cause: errors.New("boom")}
	}))
	if len(onErrs) != 2 {
		t.Fatalf("distinct wrappedShallowErr instances OnError len = %d (%v), want 2", len(onErrs), onErrs)
	}

	// 3. sliceViewErr with distinct backing arrays OR same backing array / different slice length must NOT suppress.
	b1 := []int{1, 2, 3}
	b2 := []int{1, 2, 3}
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actInner.With(func() error { return sliceViewErr{view: b1[:1], full: b1} }))
		return sliceViewErr{view: b2[:1], full: b2}
	}))
	if len(onErrs) != 2 {
		t.Fatalf("distinct backing-array sliceViewErr OnError len = %d (%v), want 2", len(onErrs), onErrs)
	}
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actInner.With(func() error { return sliceViewErr{view: b1[:1], full: b1} }))
		return sliceViewErr{view: b1[:2], full: b1}
	}))
	if len(onErrs) != 2 {
		t.Fatalf("same backing-array different-len sliceViewErr OnError len = %d (%v), want 2", len(onErrs), onErrs)
	}

	// 4. Unexported-interface-boxed closure fallback: no panic, no false suppression.
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		_ = c.Dispatch(actInner.With(func() error { return boxErr{detail: clA} }))
		return boxErr{detail: clB}
	}))
	if len(onErrs) != 2 {
		t.Fatalf("unexported-interface-boxed closure A vs B OnError len = %d (%v), want 2", len(onErrs), onErrs)
	}

	// 5. Positive dedup preserved for NaN, cyclic pointer error, and slice-bearing struct passthrough.
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		return fmt.Errorf("wrap-nan: %w", c.Dispatch(actInner.With(func() error { return floatErr(math.NaN()) })))
	}))
	if len(onErrs) != 1 {
		t.Fatalf("NaN positive dedup OnError len = %d, want 1", len(onErrs))
	}

	cyc := &cyclicPtrErr{msg: "cyc"}
	cyc.next = cyc
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		return fmt.Errorf("wrap-cyc: %w", c.Dispatch(actInner.With(func() error { return cyc })))
	}))
	if len(onErrs) != 1 {
		t.Fatalf("cyclic pointer positive dedup OnError len = %d, want 1", len(onErrs))
	}

	slicePayload := structSliceErr{items: []int{7, 8}}
	resetObs()
	_ = cx.Dispatch(actOuter.With(func(c *Cx) error {
		return fmt.Errorf("wrap-struct-slice: %w", c.Dispatch(actInner.With(func() error { return slicePayload })))
	}))
	if len(onErrs) != 1 {
		t.Fatalf("slice-bearing struct passthrough positive dedup OnError len = %d, want 1", len(onErrs))
	}
}

type actionScopeHostComp struct {
	nodeRef *Ref
	tfs     *TextFieldState
}

func (c *actionScopeHostComp) Build(*Cx) Element {
	return Div().Ref(c.nodeRef).Style(NewStyle().Width(80).Height(80).Build()).Children(
		EditableText(EditableTextSpec{State: c.tfs}).Style(NewStyle().Width(60).Height(24).Build()),
	)
}

func TestActionReportScopePreservedAcrossSyncWriteWrappers(t *testing.T) {
	t.Parallel()

	innerErr := errors.New("sync-wrapper-inner")
	derivedErr := errors.New("derived-batch-exit-err")

	t.Run("sync_write_wrappers", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		var onErrs []error
		app.OnError(func(err error) { onErrs = append(onErrs, err) })

		actInner := NewAction("wrap.inner", Mutate)
		actOuter := NewActionOf[func(*Cx) error]("wrap.outer", Mutate)
		app.On(actInner.Handle(func(*Cx) error { return innerErr }))
		app.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

		st := NewState(0)
		cst := NewCustomState(0, func(a, b int) bool { return a == b })
		cstWith := NewCustomState(0, func(a, b int) bool { return a == b })
		tfs := NewTextFieldState("hello")
		var res *Resource[int]
		nodeRef := NewRef()

		hostComp := Mount(func(ic *InitContext) *actionScopeHostComp {
			res = NewResource(
				ic,
				func(ReadContext) (int, bool) { return 0, false },
				func(ResourceContext, int) (int, error) { return 0, nil },
			)
			return &actionScopeHostComp{nodeRef: nodeRef, tfs: tfs}
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  120,
			Height: 120,
			Root:   Func(func(cx *Cx) Element { _ = st.Get(cx); _ = cst.Get(cx); return hostComp }),
		})
		defer hc.Close()
		res.Mutate(1)
		cx := &Cx{app: app, win: hc.win, nodeID: nodeRef.NodeID()}

		cases := []struct {
			name string
			run  func(*Cx) error
		}{
			{
				name: "App.Batch",
				run: func(c *Cx) error {
					var err error
					c.App().Batch(func() { err = c.Dispatch(actInner) })
					return err
				},
			},
			{
				name: "State.Update",
				run: func(c *Cx) error {
					var err error
					st.Update(func(v int) int { err = c.Dispatch(actInner); return v + 1 })
					return err
				},
			},
			{
				name: "CustomState.Update",
				run: func(c *Cx) error {
					var err error
					cst.Update(func(v int) int { err = c.Dispatch(actInner); return v + 1 })
					return err
				},
			},
			{
				name: "CustomState.UpdateWith",
				run: func(c *Cx) error {
					var err error
					cstWith.UpdateWith(c, func(v int) int { err = c.Dispatch(actInner); return v + 1 })
					return err
				},
			},
			{
				name: "TextFieldState.Edit",
				run: func(c *Cx) error {
					var err error
					tfs.Edit(func(b *TextEditBuffer) {
						end := len(b.Text())
						b.Replace(TextRange{Start: end, End: end}, "!")
						err = c.Dispatch(actInner)
					})
					return err
				},
			},
			{
				name: "Resource.MutateInPlace",
				run: func(c *Cx) error {
					outerDepth := app.actionReportDepth
					res.MutateInPlace(func(v *int) {
						*v++
					})
					if outerDepth == 0 || app.actionReportDepth != outerDepth {
						t.Errorf("Resource.MutateInPlace restored actionReportDepth = %d, want %d", app.actionReportDepth, outerDepth)
					}
					return c.Dispatch(actInner)
				},
			},
		}

		for _, tc := range cases {
			onErrs = nil
			hc.win.errLedger.entries = nil
			got := cx.Dispatch(actOuter.With(tc.run))
			if !errors.Is(got, innerErr) {
				t.Fatalf("%s returned %v, want %v", tc.name, got, innerErr)
			}
			if len(onErrs) != 1 || len(hc.win.errLedger.entries) != 1 {
				t.Fatalf("%s single-report broken: onErrs=%d ledger=%d (want 1/1)", tc.name, len(onErrs), len(hc.win.errLedger.entries))
			}
		}

		// Also prove Resource.MutateInPlace preserves errors recorded BEFORE it AND restores outer scope AFTER it.
		afterErr := errors.New("wrap-after-mutate-err")
		actAfter := NewAction("wrap.after.mutate", Mutate)
		app.On(actAfter.Handle(func(*Cx) error { return afterErr }))
		onErrs = nil
		hc.win.errLedger.entries = nil
		gotJoin := cx.Dispatch(actOuter.With(func(c *Cx) error {
			errBefore := c.Dispatch(actInner)
			res.MutateInPlace(func(v *int) { *v++ })
			errAfter := c.Dispatch(actAfter)
			return errors.Join(errBefore, errAfter)
		}))
		if !errors.Is(gotJoin, innerErr) || !errors.Is(gotJoin, afterErr) {
			t.Fatalf("Resource.MutateInPlace before+after returned %v", gotJoin)
		}
		if len(onErrs) != 2 || len(hc.win.errLedger.entries) != 2 {
			t.Fatalf("Resource.MutateInPlace before+after single-report broken: onErrs=%d ledger=%d (want 2/2)", len(onErrs), len(hc.win.errLedger.entries))
		}
	})

	// Registered CustomState.equal callback must be isolated across Set, Update, and UpdateWith,
	// while inline fn in Update and UpdateWith keeps caller action scope.
	t.Run("custom_state_equal_isolated_across_set_update_updatewith", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		var onErrs []error
		app.OnError(func(err error) { onErrs = append(onErrs, err) })

		actInner := NewAction("wrap.eq.inner", Mutate)
		actOuter := NewActionOf[func(*Cx) error]("wrap.eq.outer", Mutate)
		app.On(actInner.Handle(func(*Cx) error { return innerErr }))
		app.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

		var liveCx *Cx
		eqDispatch := false
		eqDepth := uint32(99)
		cst := NewCustomState(0, func(a, b int) bool {
			if eqDispatch && liveCx != nil {
				eqDepth = app.actionReportDepth
				_ = liveCx.Dispatch(actInner)
			}
			return a == b
		})
		nodeRef := NewRef()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  100,
			Height: 100,
			Root:   Func(func(cx *Cx) Element { _ = cst.Get(cx); return Div().Ref(nodeRef) }),
		})
		defer hc.Close()
		liveCx = &Cx{app: app, win: hc.win, nodeID: nodeRef.NodeID()}

		for _, tc := range []struct {
			name string
			step func(*Cx)
		}{
			{
				name: "CustomState.Set",
				step: func(*Cx) { cst.Set(cst.Peek() + 1) },
			},
			{
				name: "CustomState.Update",
				step: func(*Cx) { cst.Update(func(v int) int { return v + 1 }) },
			},
			{
				name: "CustomState.UpdateWith",
				step: func(c *Cx) { cst.UpdateWith(c, func(v int) int { return v + 1 }) },
			},
		} {
			onErrs = nil
			hc.win.errLedger.entries = nil
			eqDispatch = true
			eqDepth = 99
			_ = liveCx.Dispatch(actOuter.With(func(c *Cx) error {
				tc.step(c)
				return innerErr
			}))
			eqDispatch = false
			if eqDepth != 0 {
				t.Fatalf("%s equal saw actionReportDepth=%d, want 0", tc.name, eqDepth)
			}
			if len(onErrs) != 2 || len(hc.win.errLedger.entries) != 2 {
				t.Fatalf("%s equal isolation failed: onErrs=%d ledger=%d (want 2/2)", tc.name, len(onErrs), len(hc.win.errLedger.entries))
			}
		}
	})

	// Cross-App nested void callback on a shared UI goroutine must isolate prevApp's action scope
	// and restore prevApp's depth/mark on exit.
	t.Run("cross_app_nested_void_callback_isolates_prev_app_action_scope", func(t *testing.T) {
		t.Parallel()
		app1 := NewApp()
		app2 := NewApp()
		var onErrs1 []error
		app1.OnError(func(err error) { onErrs1 = append(onErrs1, err) })

		actInner1 := NewAction("wrap.xapp.inner1", Mutate)
		actOuter1 := NewActionOf[func(*Cx) error]("wrap.xapp.outer1", Mutate)
		app1.On(actInner1.Handle(func(*Cx) error { return innerErr }))
		app1.On(actOuter1.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

		var cx1 *Cx
		nestedDepth1 := uint32(99)
		cst2 := NewCustomState(0, func(a, b int) bool {
			if cx1 != nil {
				nestedDepth1 = app1.actionReportDepth
				_ = cx1.Dispatch(actInner1)
			}
			return a == b
		})
		ref1 := NewRef()
		hc1 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app1,
			Width:  80,
			Height: 80,
			Root:   Div().Ref(ref1),
		})
		defer hc1.Close()
		hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app2,
			Width:  80,
			Height: 80,
			Root:   Func(func(cx *Cx) Element { _ = cst2.Get(cx); return Div() }),
		})
		defer hc2.Close()
		cx1 = &Cx{app: app1, win: hc1.win, nodeID: ref1.NodeID()}

		// 1. Inside app1 action, app2's CustomState.Set runs equal under pushActiveUIApp(app2):
		//    app1's action scope must be zeroed during equal so app1's outer return reports twice (2/2).
		_ = cx1.Dispatch(actOuter1.With(func(*Cx) error {
			cst2.Set(1)
			return innerErr
		}))
		if nestedDepth1 != 0 {
			t.Fatalf("cross-app void callback saw prevApp actionReportDepth=%d, want 0", nestedDepth1)
		}
		if len(onErrs1) != 2 || len(hc1.win.errLedger.entries) != 2 {
			t.Fatalf("cross-app void callback leaked into prevApp action scope: onErrs=%d ledger=%d (want 2/2)", len(onErrs1), len(hc1.win.errLedger.entries))
		}

		// 2. After app2's void callback exits, app1's outer action scope must be restored so a subsequent
		//    cx1.Dispatch(actInner1) returned from outer deduplicates cleanly.
		onErrs1 = nil
		hc1.win.errLedger.entries = nil
		_ = cx1.Dispatch(actOuter1.With(func(c *Cx) error {
			cst2.Set(2)
			return c.Dispatch(actInner1)
		}))
		if len(onErrs1) != 2 || len(hc1.win.errLedger.entries) != 2 {
			t.Fatalf("post-cross-app restored prevApp dedup failed: onErrs=%d ledger=%d (want 2/2)", len(onErrs1), len(hc1.win.errLedger.entries))
		}
	})

	// Derived OnError and Effect triggered on App.Batch exit must each run in an isolated action scope.
	t.Run("batch_exit_derived_onerror_and_effect_isolated_scope", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		var onErrs []error
		onErrDepth := uint32(99)
		onErrDispatched := false
		actInner := NewAction("wrap.batch.inner", Mutate)
		actDerived := NewAction("wrap.batch.derived", Mutate)
		actOuter := NewActionOf[func(*Cx) error]("wrap.batch.outer", Mutate)
		app.On(actInner.Handle(func(*Cx) error { return innerErr }))
		app.On(actDerived.Handle(func(*Cx) error { return derivedErr }))
		app.On(actOuter.Handle(func(c *Cx, fn func(*Cx) error) error { return fn(c) }))

		var cx *Cx
		app.OnError(func(err error) {
			onErrs = append(onErrs, err)
			if any(err) == any(innerErr) && !onErrDispatched && cx != nil {
				onErrDispatched = true
				onErrDepth = app.actionReportDepth
				_ = cx.Dispatch(actDerived)
			}
		})

		effectTrigger := NewState(0)
		effectDepth := uint32(99)
		effectRan := 0
		nodeRef := NewRef()
		tfs := NewTextFieldState("hello")
		hostComp := Mount(func(ic *InitContext) *actionScopeHostComp {
			Effect(ic, func(ecx *Cx) func() {
				v := effectTrigger.Get(ecx)
				if v > 0 && cx != nil {
					effectRan++
					effectDepth = app.actionReportDepth
					_ = cx.Dispatch(actDerived)
				}
				return nil
			})
			return &actionScopeHostComp{nodeRef: nodeRef, tfs: tfs}
		})
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  120,
			Height: 120,
			Root:   hostComp,
		})
		defer hc.Close()
		cx = &Cx{app: app, win: hc.win, nodeID: nodeRef.NodeID()}

		got := cx.Dispatch(actOuter.With(func(c *Cx) error {
			var err error
			c.App().Batch(func() {
				effectTrigger.Set(1)
				err = c.Dispatch(actInner)
			})
			return err
		}))
		hc.Settle()
		if !errors.Is(got, innerErr) {
			t.Fatalf("outer err = %v, want %v", got, innerErr)
		}
		if onErrDepth != 0 {
			t.Fatalf("Batch-exit OnError saw actionReportDepth = %d, want 0", onErrDepth)
		}
		if effectRan != 1 || effectDepth != 0 {
			t.Fatalf("Batch-exit Effect ran=%d actionReportDepth=%d, want 1/0", effectRan, effectDepth)
		}
		// Expect: innerErr once (deduped across outer return) + derivedErr from OnError + derivedErr from Effect = 3.
		if len(onErrs) != 3 || any(onErrs[0]) != any(innerErr) || any(onErrs[1]) != any(derivedErr) || any(onErrs[2]) != any(derivedErr) {
			t.Fatalf("batch-exit isolated OnError sequence = %v, want [innerErr, derivedErr, derivedErr]", onErrs)
		}
	})

	// White-box: computedContext.popActiveApp restores actionReportDepth even when uiGID == 0.
	t.Run("computed_context_pop_active_app_zero_uigid", func(t *testing.T) {
		t.Parallel()
		zeroApp := NewApp()
		zeroApp.uiGID.Store(0)
		zeroApp.actionReportDepth = 2
		var cc computedContext
		cc.attachGuard(zeroApp)
		if cc.activeAppTok.pushed || cc.activeAppTok.actionScopeApp != zeroApp || zeroApp.actionReportDepth != 0 {
			t.Fatalf("attachGuard state = tok:%+v depth:%d, want !pushed, actionScopeApp=zeroApp, depth=0", cc.activeAppTok, zeroApp.actionReportDepth)
		}
		cc.popActiveApp()
		if zeroApp.actionReportDepth != 2 || cc.activeAppTok.actionScopeApp != nil {
			t.Fatalf("popActiveApp leaked actionReportDepth = %d tok=%+v, want 2/cleared", zeroApp.actionReportDepth, cc.activeAppTok)
		}
		// Idempotent second call.
		cc.popActiveApp()
		if zeroApp.actionReportDepth != 2 {
			t.Fatalf("second popActiveApp mutated actionReportDepth = %d, want 2", zeroApp.actionReportDepth)
		}
		zeroApp.computedDepth--
	})
}

type unexpIfaceFuncErr struct {
	payload any
}

func (unexpIfaceFuncErr) Error() string { return "unexp-iface-func-err" }
