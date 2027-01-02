package core

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// P1-1: an accepted edit that does not come from the IME ends the composition
// it overwrites and retires the session, so late platform events are rejected.
// An edit its InputFilter rejects leaves document, composition, and session alone.
func TestIMEForeignEditEndsComposition(t *testing.T) {
	edits := map[string]struct {
		apply func(hc *headlessCore, value string)
		want  string
	}{
		"text": {func(hc *headlessCore, value string) { hc.win.sendText(value) }, "basenew"},
		"paste": {func(hc *headlessCore, value string) {
			hc.win.deliverPaste(platform.PasteData{Text: value, HasText: true})
		}, "basenew"},
	}
	for name, edit := range edits {
		for _, queued := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/queued=%v", name, queued), func(t *testing.T) {
				st := NewTextFieldState("base")
				composingInChange := false
				var hc *headlessCore
				hc = newIMEHeadless(t, EditableText(EditableTextSpec{
					State:      st,
					LineLimits: SingleLine(),
					InputFilter: func(change TextEditChange) (string, TextSelection, bool) {
						return change.NewText, change.NewSelection, !strings.Contains(change.NewText, "bad")
					},
					OnChange: func(*Cx, string) { composingInChange = composingInChange || hc.win.ime.comp.active },
				}).ID("ed").Style(imeFieldStyle()), 260, 100)
				hc.win.setIMECaptureHook(&spyIMECommitSink{})
				focusEditableByID(t, hc, "ed")
				hc.win.sendPreedit("ni", 2)
				hc.Frame()
				session, ext := hc.win.ime.session.id, hc.win.ime.externalInvalidation
				run := func(value string) {
					if queued {
						hc.win.pipeline.enqueuePostEvent(func() {})
					}
					edit.apply(hc, value)
				}

				run("bad")
				hc.SettleSync()
				if st.PeekText() != "base" || !hc.win.ime.comp.active || hc.win.ime.session.id != session || hc.win.ime.externalInvalidation != ext {
					t.Fatalf("rejected edit: text=%q comp=%v session=%d->%d ext=%d->%d", st.PeekText(), hc.win.ime.comp.active,
						session, hc.win.ime.session.id, ext, hc.win.ime.externalInvalidation)
				}

				run("new")
				hc.win.sendIMECommit(platform.IMECommitEvent{Session: session, FromComposition: true, Text: "你"})
				hc.SettleSync()
				if st.PeekText() != edit.want || hc.win.ime.comp.active || composingInChange {
					t.Fatalf("accepted edit: text=%q comp=%v composingInChange=%v, want %q", st.PeekText(), hc.win.ime.comp.active, composingInChange, edit.want)
				}
				if now := hc.win.ime.session.id; now == 0 || now == session || hc.win.ime.externalInvalidation == ext {
					t.Fatalf("session was not retired: %d->%d ext=%d->%d", session, now, ext, hc.win.ime.externalInvalidation)
				}
				hc.win.sendIMECommit(platform.IMECommitEvent{Session: hc.win.ime.session.id, Text: "!"})
				if st.PeekText() != edit.want+"!" {
					t.Fatalf("rotated session rejected input: %q", st.PeekText())
				}
				assertSettledOracle(t, hc, "after foreign edit")
			})
		}
	}
}

// A semantic set_value never replaces text that is still being composed.
func TestIMESetValueKeepsComposition(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued=%v", queued), func(t *testing.T) {
			st := NewTextFieldState("base")
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
			hc.win.setIMECaptureHook(&spyIMECommitSink{})
			focusEditableByID(t, hc, "ed")
			hc.win.sendPreedit("ni", 2)
			hc.Frame()
			session, ext := hc.win.ime.session.id, hc.win.ime.externalInvalidation
			if queued {
				hc.win.pipeline.enqueuePostEvent(func() {})
			}
			hc.PerformAction("ed", "set_value", "new")
			hc.SettleSync()
			if st.PeekText() != "base" || !hc.win.ime.comp.active || hc.win.ime.session.id != session || hc.win.ime.externalInvalidation != ext {
				t.Fatalf("blocked set_value: text=%q comp=%v session=%d->%d ext=%d->%d", st.PeekText(), hc.win.ime.comp.active,
					session, hc.win.ime.session.id, ext, hc.win.ime.externalInvalidation)
			}
			hc.win.sendIMECommit(platform.IMECommitEvent{Session: session, FromComposition: true, Text: "你"})
			hc.PerformAction("ed", "set_value", "new")
			hc.SettleSync()
			if st.PeekText() != "new" || hc.win.ime.comp.active {
				t.Fatalf("set_value after the commit: text=%q comp=%v", st.PeekText(), hc.win.ime.comp.active)
			}
			assertSettledOracle(t, hc, "after set_value")
		})
	}
}

// P1-2: a lifecycle hook that hides or deactivates the window while a discrete
// flush is running never re-enters OnDismiss or OnBlur from inside that call.
func TestIMELifecycleHookExitDoesNotReenterCallbacks(t *testing.T) {
	exits := map[string]func(*Window){
		"hide":       func(w *Window) { w.Hide() },
		"deactivate": func(w *Window) { w.setActive(false) },
	}
	for name, exit := range exits {
		for _, hook := range []string{"mount", "unmount"} {
			t.Run(name+"/"+hook, func(t *testing.T) {
				st := NewTextFieldState("a")
				flip := NewState(false)
				refB := NewRef()
				inHook := false
				hookRuns, wakes := 0, 0
				var events []string
				note := func(event string) {
					if inHook {
						t.Errorf("%s ran inside the lifecycle hook", event)
					}
					events = append(events, event)
				}
				var hc *headlessCore
				leave := func() {
					hookRuns++
					if hc.win.input.flush.phase != flushRunning || hc.app.batchDepth == 0 {
						t.Errorf("hook ran outside a running flush: phase=%v batchDepth=%d", hc.win.input.flush.phase, hc.app.batchDepth)
					}
					depth, before := hc.app.batchDepth, wakes
					inHook = true
					exit(hc.win)
					hc.win.flushPostEventsIfSafe()
					inHook = false
					if hc.app.batchDepth != depth {
						t.Errorf("exit unbalanced the batch: %d -> %d", depth, hc.app.batchDepth)
					}
					if wakes == before {
						t.Error("deferred exit work did not wake the host")
					}
				}
				hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
					// Reading WindowActive makes the exit open its own nested batch.
					_ = cx.WindowActive()
					children := []Element{
						EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()),
						Div().ID("a").Focusable(true).Style(imeFieldStyle()).OnBlur(func(*Cx) { note("blur") }),
						Div().ID("b").Ref(refB).Focusable(true).Style(imeFieldStyle()),
						Overlay(OverlaySpec{
							Position:              &Point{X: 10, Y: 100},
							DismissOnOutsideClick: true,
							OnDismiss:             func(*Cx) { note("dismiss") },
							Content:               func(*Cx) Element { return Div().Style(imeFieldStyle()) },
						}),
					}
					if flip.Get(cx) == (hook == "mount") {
						comp := &mountHookComp{}
						if hook == "mount" {
							comp.onMount = func(*Cx) { leave() }
						} else {
							comp.onUnmount = leave
						}
						children = append(children, Mount(func(*InitContext) *mountHookComp { return comp }))
					}
					return Column(children...)
				}), 260, 200)
				aID, err := hc.win.pipeline.tree.lookupByID("a")
				if err != nil {
					t.Fatal(err)
				}
				sendEditMouseDown(hc, Point{X: 15, Y: 105}, ModifierNone, 1)
				hc.Focus(uint64(aID))
				hc.SettleSync()
				hc.win.setOnNeedsFrame(func() { wakes++ })

				flip.Set(true)
				refB.Focus(hc.win.pipeline.tree.baseCx())
				if hc.win.sendKey(KeyEvent{Key: KeyF1}) {
					t.Fatal("key was consumed by an exiting window")
				}
				if hookRuns != 1 || hc.win.isVisibleActive() {
					t.Fatalf("hookRuns=%d visibleActive=%v", hookRuns, hc.win.isVisibleActive())
				}
				if !hc.win.input.hasRetainedButtons() {
					t.Fatal("aborted flush forgot the button still held down")
				}
				hc.SettleSync()
				hc.win.flushPostEventsIfSafe()
				slices.Sort(events)
				if want := []string{"blur", "dismiss"}; !slices.Equal(events, want) {
					t.Fatalf("events = %v, want each of %v once", events, want)
				}
				if hc.app.batchDepth != 0 || hc.win.input.flush.phase != flushIdle {
					t.Fatalf("leaked batchDepth=%d phase=%v", hc.app.batchDepth, hc.win.input.flush.phase)
				}
				hc.win.show()
				hc.win.setActive(true)
				assertSettledOracle(t, hc, "after resume")
			})
		}
	}
}

// P1-3: hiding the preedit of a scrolling field inside a modeless overlay
// settles that overlay before the same frame paints instead of leaking summary
// dirt. The probe runs in paint because the blur the modal causes afterwards
// dirties the field again for the next frame.
func TestOverlayModalHidesOverlayPreeditSettlesInOneFrame(t *testing.T) {
	fieldStyle := NewStyle().Width(200).Height(44).Build()
	panelStyle := NewStyle().Width(60).Height(20).Build()
	for _, nested := range []bool{false, true} {
		t.Run(fmt.Sprintf("nested=%v", nested), func(t *testing.T) {
			st := NewTextFieldState("one\ntwo\nthree\nfour")
			modal := NewState(false)
			var probe func()
			hc := newIMEHeadless(t, Func(func(cx *Cx) Element {
				layer := Element(EditableText(EditableTextSpec{State: st, LineLimits: MultiLine(2, 2)}).ID("ed").Style(fieldStyle))
				if nested {
					inner := layer
					layer = Overlay(OverlaySpec{Position: &Point{X: 20, Y: 20}, Content: func(*Cx) Element { return inner }})
				}
				children := []Element{Overlay(OverlaySpec{Position: &Point{X: 10, Y: 10}, Content: func(*Cx) Element { return Div(layer) }})}
				if modal.Get(cx) {
					children = append(children, Overlay(OverlaySpec{
						Modal:    true,
						Position: &Point{X: 20, Y: 120},
						Content:  func(*Cx) Element { return Canvas(func(*Painter) { probe() }).Style(panelStyle) },
					}))
				}
				return Column(children...)
			}), 260, 200)
			edID := focusEditableByID(t, hc, "ed")
			tree := hc.win.pipeline.tree
			preedit := strings.Repeat("line\n", 6)
			hc.win.sendPreedit(preedit, len(preedit))
			hc.win.enqueueRevealEditableCaret(edID)
			hc.SettleSync()
			node := tree.arena.resolve(edID)
			composingHeight := node.scrollCold().contentSize.Height
			if node.cold.editable.preedit == nil || node.scrollCold().offset.Y <= 0 {
				t.Fatalf("setup: preedit=%v offset=%v", node.cold.editable.preedit != nil, node.scrollCold().offset)
			}

			probes := 0
			probe = func() {
				probes++
				if root := tree.rootNode(); root.dirty&subDirtyOverlay != 0 {
					t.Errorf("root.dirty = %b leaked subDirtyOverlay", root.dirty)
				}
				for ov := enclosingOverlay(node); ov != nil; ov = enclosingOverlay(ov.parentPtr) {
					if dirty := ov.overlayCold().ovDirty; dirty&ovDirtySummary != 0 || ov.dirty&subDirtyOverlay != 0 {
						t.Errorf("overlay %v leaked ovDirty=%b dirty=%b", ov.id, dirty, ov.dirty)
					}
				}
			}
			modal.Set(true)
			hc.Frame()
			if probes == 0 {
				t.Fatal("modal frame did not paint")
			}
			probe = func() {}
			assertFrameOracle(t, hc, "modal frame")
			if node.cold.editable.preedit != nil || node.scrollCold().contentSize.Height >= composingHeight {
				t.Fatalf("modal frame kept the preedit: preedit=%v height=%v->%v",
					node.cold.editable.preedit != nil, composingHeight, node.scrollCold().contentSize.Height)
			}
			assertSettledOracle(t, hc, "after modal")
			if root := tree.rootNode(); root.dirty&subDirtyOverlay != 0 || !hc.win.isQuiescentForAgent() {
				t.Fatalf("settled window: root.dirty=%b quiescent=%v", root.dirty, hc.win.isQuiescentForAgent())
			}
		})
	}
}

// P1-4: focus moved by an effect of the flush that admits an input settles
// before that input is dispatched, so nothing edits the field being left.
func TestIMEEffectFocusMoveKeepsLeavingFieldText(t *testing.T) {
	mod := modKeyForOS(runtime.GOOS)
	inputs := map[string]struct {
		send func(w *Window)
		want string
	}{
		"select_all_backspace": {func(w *Window) {
			w.sendKey(KeyEvent{Key: "a", Modifiers: mod})
			w.sendKey(KeyEvent{Key: KeyBackspace})
		}, ""},
		"backspace": {func(w *Window) { w.sendKey(KeyEvent{Key: KeyBackspace}) }, "worl"},
		"text":      {func(w *Window) { w.sendText("X") }, "worldX"},
	}
	for name, in := range inputs {
		for _, composing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/composing=%v", name, composing), func(t *testing.T) {
				stA, stB := NewTextFieldState("hello"), NewTextFieldState("world")
				refB := NewRef()
				open := NewState(false)
				var hc *headlessCore
				hc = newIMEHeadless(t, Func(func(cx *Cx) Element {
					children := []Element{
						EditableText(EditableTextSpec{State: stA, LineLimits: SingleLine()}).ID("a").Style(imeFieldStyle()),
						EditableText(EditableTextSpec{State: stB, LineLimits: SingleLine()}).ID("b").Ref(refB).Style(imeFieldStyle()),
					}
					if open.Get(cx) {
						children = append(children, Mount(func(ic *InitContext) *mountHookComp {
							Effect(ic, func(*Cx) func() {
								refB.Focus(hc.win.pipeline.tree.baseCx())
								return nil
							})
							return &mountHookComp{}
						}))
					}
					return Column(children...)
				}), 260, 140)
				focusEditableByID(t, hc, "a")
				want := "hello"
				if composing {
					hc.win.sendPreedit("ni", 2)
					hc.Frame()
					want = "helloni"
				}
				open.Set(true)
				in.send(hc.win)
				hc.SettleSync()
				if stA.PeekText() != want || stB.PeekText() != in.want {
					t.Fatalf("a=%q b=%q, want %q and %q", stA.PeekText(), stB.PeekText(), want, in.want)
				}
				assertSettledOracle(t, hc, "after focus move")
			})
		}
	}

	// A focus chain longer than one flush settles defers the input instead of
	// dropping it or handing it to a node focus is only passing through.
	chained := map[string]struct {
		send func(hc *headlessCore)
		want string
	}{
		"backspace_text": {func(hc *headlessCore) {
			hc.win.sendKey(KeyEvent{Key: KeyBackspace})
			hc.win.sendText("X")
		}, "worlX"},
		"text": {func(hc *headlessCore) { hc.win.sendText("X") }, "worldX"},
		"paste": {func(hc *headlessCore) {
			hc.win.deliverPaste(platform.PasteData{Text: "P", HasText: true})
		}, "worldP"},
		// A clipboard read started before focus moved is deferred like any input,
		// then dropped with the context it was read for.
		"async_paste": {func(hc *headlessCore) { hc.win.dispatchAsyncPasteSync(&pendingAsyncPaste{text: "P"}) }, "world"},
		"set_value":   {func(hc *headlessCore) { hc.PerformAction("last", "set_value", "new") }, "new"},
		"click": {func(hc *headlessCore) {
			field := imeFieldGeometryForTest(hc, hc.win.pipeline.tree.ids.semNodeByID["last"])
			sendEditMouseDown(hc, Point{X: field.X + 1, Y: field.Y + 6}, ModifierNone, 1)
			sendEditMouseUp(hc, Point{X: field.X + 1, Y: field.Y + 6})
			hc.win.sendText("X")
		}, "Xworld"},
		"wheel": {func(hc *headlessCore) {
			hc.win.sendWheel(WheelEvent{Position: Point{X: 5, Y: 5}, Delta: Point{Y: 1}})
			hc.win.sendText("X")
		}, "worldX"},
	}
	for name, in := range chained {
		for _, hops := range []int{maxFocusSettleFlushes + 1, 3*maxFocusSettleFlushes + 1} {
			t.Run(fmt.Sprintf("chain/%s/hops=%d", name, hops), func(t *testing.T) {
				stFirst, stLast := NewTextFieldState("hello"), NewTextFieldState("world")
				var early []string
				refs := make([]*Ref, hops)
				children := []Element{EditableText(EditableTextSpec{State: stFirst, LineLimits: SingleLine()}).ID("first").Style(imeFieldStyle())}
				for i := range refs {
					refs[i] = NewRef()
				}
				for i, ref := range refs[:hops-1] {
					children = append(children, Div().Ref(ref).Focusable(true).Style(NewStyle().Width(200).Height(4).Build()).
						OnFocus(func(cx *Cx) { refs[i+1].Focus(cx) }).
						OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
							early = append(early, fmt.Sprintf("%d:%s", i, ev.Key))
							return false
						}).
						OnTextInput(func(_ *Cx, value string) { early = append(early, fmt.Sprintf("%d:%s", i, value)) }))
				}
				children = append(children, EditableText(EditableTextSpec{State: stLast, LineLimits: SingleLine()}).ID("last").Ref(refs[hops-1]).Style(imeFieldStyle()))
				hc := newIMEHeadless(t, Column(children...), 260, 200)
				focusEditableByID(t, hc, "first")
				wakes := 0
				hc.win.setOnNeedsFrame(func() { wakes++ })

				refs[0].Focus(hc.win.pipeline.tree.baseCx())
				in.send(hc)
				if stLast.PeekText() != "world" || !hc.win.hasPendingFocusSettlement() || !hc.win.input.hasPendingInputs() {
					t.Fatalf("before settling: last=%q focusPending=%v inputPending=%v", stLast.PeekText(),
						hc.win.hasPendingFocusSettlement(), hc.win.input.hasPendingInputs())
				}
				for frames := 0; wakes > 0; frames++ {
					if frames > hops {
						t.Fatalf("host still woken after %d frames", frames)
					}
					wakes = 0
					hc.Frame()
				}
				if stFirst.PeekText() != "hello" || stLast.PeekText() != in.want || len(early) != 0 {
					t.Fatalf("first=%q last=%q early=%v, want last=%q", stFirst.PeekText(), stLast.PeekText(), early, in.want)
				}
				assertSettledOracle(t, hc, "after focus chain")
			})
		}
	}
}

// P1-4: a focus intent still pending at dispatch time neither opens the L0 key
// guard of the composing field nor lets text land in it.
func TestIMEPendingFocusLeavingGuardsDispatch(t *testing.T) {
	stA, stB := NewTextFieldState("hello"), NewTextFieldState("world")
	hc := newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: stA, LineLimits: SingleLine()}).ID("a").Style(imeFieldStyle()),
		EditableText(EditableTextSpec{State: stB, LineLimits: SingleLine()}).ID("b").Style(imeFieldStyle()),
	), 260, 140)
	aID := focusEditableByID(t, hc, "a")
	bID, _ := hc.win.pipeline.tree.lookupByID("b")
	hc.win.sendPreedit("ni", 2)
	hc.Frame()
	hc.Focus(uint64(bID))
	if !hc.win.hasPendingFocusLeaving(aID) || !hc.win.isIMEComposingNode(aID) || hc.win.isIMEComposingNode(bID) {
		t.Fatalf("leaving=%v composing a=%v b=%v", hc.win.hasPendingFocusLeaving(aID), hc.win.isIMEComposingNode(aID), hc.win.isIMEComposingNode(bID))
	}
	dispatch := func(fn func()) {
		hc.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		fn()
		hc.win.input.leaveInputDispatch()
	}
	dispatch(func() {
		if !hc.win.dispatchKeyEvent(KeyEvent{Key: KeyBackspace}) {
			t.Error("L0 guard let a key through to the composing field")
		}
		hc.win.dispatchTextEvent("X")
	})
	if stA.PeekText() != "hello" || !hc.win.ime.comp.active {
		t.Fatalf("leaving field was edited: text=%q comp=%v", stA.PeekText(), hc.win.ime.comp.active)
	}
	hc.SettleSync()
	if stA.PeekText() != "helloni" || stB.PeekText() != "world" {
		t.Fatalf("after settle: a=%q b=%q", stA.PeekText(), stB.PeekText())
	}
	var nilWin *Window
	if nilWin.isIMEComposingNode(aID) {
		t.Fatal("nil window reports a composing node")
	}

	// The same guard covers a Div text target, whose own key handler may be what
	// moves focus away before the fallback text of that key is dispatched.
	stEd, stRO := NewTextFieldState("ed"), NewTextFieldState("ro")
	refDiv, refEd, refRO := NewRef(), NewRef(), NewRef()
	var got []string
	reported := 0
	var click editableClickRecord
	var hcDiv *headlessCore
	hcDiv = newIMEHeadless(t, Column(
		EditableText(EditableTextSpec{State: stEd, LineLimits: SingleLine()}).ID("ed").Ref(refEd).Style(imeFieldStyle()),
		EditableText(EditableTextSpec{State: stRO, LineLimits: SingleLine(), ReadOnly: true}).ID("ro").Ref(refRO).Style(imeFieldStyle()),
		Div().Ref(refDiv).Focusable(true).Style(imeFieldStyle()).
			OnKeyDown(func(cx *Cx, _ KeyEvent) bool {
				hcDiv.win.input.editable.lastClick = click
				refEd.Focus(cx)
				return false
			}).
			OnTextInput(func(_ *Cx, value string) { got = append(got, value) }),
	), 260, 140)
	hcDiv.app.OnError(func(err error) {
		if errors.Is(err, errInvalidUTF8Text) {
			reported++
		}
	})
	focusEditableByID(t, hcDiv, "ed")
	sendEditMouseDown(hcDiv, Point{X: 10, Y: 10}, ModifierNone, 1)
	sendEditMouseUp(hcDiv, Point{X: 10, Y: 10})
	click = hcDiv.win.input.editable.lastClick
	if click.count != 1 {
		t.Fatalf("setup click = %+v", click)
	}
	dispatchText := func(value string) {
		hcDiv.win.input.enterInputDispatch(0, PointerMouse, 0, PointerButtonNone)
		hcDiv.win.dispatchTextEvent(value)
		hcDiv.win.input.leaveInputDispatch()
	}
	assertUntouched := func(where string) {
		t.Helper()
		if len(got) != 0 || reported != 0 || hcDiv.win.input.editable.lastClick != click || stEd.PeekText() != "ed" || stRO.PeekText() != "ro" {
			t.Fatalf("%s: got=%q reported=%d click=%+v ed=%q ro=%q", where, got, reported,
				hcDiv.win.input.editable.lastClick, stEd.PeekText(), stRO.PeekText())
		}
	}
	focus := func(ref *Ref) {
		ref.Focus(hcDiv.win.pipeline.tree.baseCx())
		hcDiv.SettleSync()
		hcDiv.win.input.editable.lastClick = click
	}

	focus(refDiv)
	dispatchText("\n")
	assertUntouched("line break on a Div")
	refEd.Focus(hcDiv.win.pipeline.tree.baseCx())
	dispatchText("X")
	dispatchText("\xff")
	assertUntouched("text for a leaving Div")
	focus(refRO)
	dispatchText("\xff")
	assertUntouched("text for a read-only field")
	hcDiv.Blur()
	hcDiv.SettleSync()
	dispatchText("\xff")
	assertUntouched("text without a target")

	focus(refDiv)
	hcDiv.win.pipeline.enqueuePostEvent(func() {})
	if !hcDiv.win.sendKeyWithFallback(KeyEvent{Key: "x"}, "x", true) || !hcDiv.win.input.hasPendingInputs() {
		t.Fatal("setup: key was not queued")
	}
	hcDiv.SettleSync()
	assertUntouched("fallback text of a key that moved focus")

	focus(refDiv)
	dispatchText("\xff")
	if reported != 1 || len(got) != 0 || hcDiv.win.input.editable.lastClick.count != 0 {
		t.Fatalf("invalid text for a live Div: got=%q reported=%d click=%+v", got, reported, hcDiv.win.input.editable.lastClick)
	}
	dispatchText("Y")
	if !slices.Equal(got, []string{"Y"}) {
		t.Fatalf("text for a live Div = %q", got)
	}
}

// P1-5: visibility requested from a callback wins over the transition in
// progress, and the native window is told exactly once, after the core settled.
func TestIMEReentrantVisibilityKeepsNativeInSync(t *testing.T) {
	cases := map[string]struct {
		exit        func(w *Window, native *imeSpyRealWindow)
		reenter     func(w *Window)
		reselect    func(w *Window)
		wantHidden  bool
		wantHideCnt int
		wantRaise   int
	}{
		"hide_then_activate": {
			exit:      func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:   func(w *Window) { w.Activate() },
			wantRaise: 1,
		},
		"hide_then_hide": {
			exit:        func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:     func(w *Window) { w.Hide() },
			wantHidden:  true,
			wantHideCnt: 1,
		},
		"hide_reenter_then_activate": {
			exit:      func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:   func(w *Window) { w.Hide() },
			reselect:  func(w *Window) { w.Activate() },
			wantRaise: 1,
		},
		"deactivate_then_hide": {
			exit:        func(_ *Window, native *imeSpyRealWindow) { native.h.FocusChanged(false) },
			reenter:     func(w *Window) { w.Hide() },
			wantHidden:  true,
			wantHideCnt: 1,
		},
		// The setup Hide leaves the native visibility mirror hidden; the Hide queued
		// behind Activate settles before any native show runs, so declarative
		// reconciliation elides a redundant second native Hide.
		"activate_then_hide": {
			exit: func(w *Window, _ *imeSpyRealWindow) {
				w.Hide()
				w.pipeline.enqueuePostEvent(w.Hide)
				w.Activate()
			},
			wantHidden:  true,
			wantHideCnt: 1,
		},
		"hide_then_queued_activate": {
			exit:      func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:   func(w *Window) { w.pipeline.enqueuePostEvent(w.Activate) },
			wantRaise: 1,
		},
		// A visibility the core settles on without a request of its own still wins.
		"hide_then_core_show": {
			exit:    func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter: func(w *Window) { w.show() },
		},
		"activate_then_core_hide": {
			exit: func(w *Window, _ *imeSpyRealWindow) {
				w.Hide()
				w.pipeline.enqueuePostEvent(w.hide)
				w.Activate()
			},
			wantHidden:  true,
			wantHideCnt: 1,
		},
		// Repeated Hide is idempotent once the native visibility mirror is hidden,
		// whereas Activate retains edge raise/focus semantics on every explicit call.
		"repeated_hide_and_activate": {
			exit: func(w *Window, _ *imeSpyRealWindow) {
				w.Hide()
				w.Hide()
				w.Activate()
				w.Activate()
			},
			wantHideCnt: 1,
			wantRaise:   2,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st := NewTextFieldState("")
			var win *Window
			field := EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					if tc.reenter != nil {
						tc.reenter(win)
					}
				},
				OnSelectionChange: func(*Cx, TextSelection) {
					if tc.reselect != nil {
						tc.reselect(win)
					}
				},
			}).ID("ed").Style(imeFieldStyle())
			runIMERealWindow(t, WindowOptions{}, field, func(w *Window, native *imeSpyRealWindow) {
				win = w
				w.sendPreedit("ni", 2)
				raised := native.activateCnt
				native.onHide = func() {
					if !w.hidden {
						t.Error("native Hide ran before the core settled on hidden")
					}
				}
				tc.exit(w, native)
				if st.PeekText() != "ni" || w.hidden != tc.wantHidden || w.Visible() == tc.wantHidden {
					t.Fatalf("text=%q hidden=%v, want hidden=%v", st.PeekText(), w.hidden, tc.wantHidden)
				}
				if native.hideCnt != tc.wantHideCnt || native.activateCnt-raised != tc.wantRaise {
					t.Fatalf("native Hide x%d Activate x%d, want hide=%d activate=%d",
						native.hideCnt, native.activateCnt-raised, tc.wantHideCnt, tc.wantRaise)
				}
			})
		})
	}

	// Without a native window Activate is core state, so from a composition
	// callback it cancels the exit in progress instead of following it.
	for _, exit := range []string{"hide", "deactivate"} {
		t.Run("headless_"+exit+"_then_activate", func(t *testing.T) {
			st := NewTextFieldState("")
			var win *Window
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange:   func(*Cx, string) { win.Activate() },
			}).ID("ed").Style(imeFieldStyle()), 260, 100)
			win = hc.win
			focusEditableByID(t, hc, "ed")
			gen := win.deactivateGen
			win.sendPreedit("ni", 2)
			if exit == "hide" {
				win.Hide()
			} else {
				win.setActive(false)
			}
			if st.PeekText() != "ni" || win.hidden || !win.active || win.deactivateGen != gen {
				t.Fatalf("text=%q hidden=%v active=%v deactivations=%d", st.PeekText(), win.hidden, win.active, win.deactivateGen-gen)
			}
		})
	}
	hc := newIMEHeadless(t, Div(), 100, 100)
	hc.win.setActive(false)
	hc.win.Hide()
	hc.win.Activate()
	if hc.win.hidden || !hc.win.active {
		t.Fatalf("headless Activate: hidden=%v active=%v", hc.win.hidden, hc.win.active)
	}
}

// P1-5: geometry queried by CommitComposition while the window deactivates
// matches the scrolled field still on screen.
func TestIMEExitCommitQueriesKeepPresentedScroll(t *testing.T) {
	for _, exit := range []string{"deactivate", "hide"} {
		t.Run(exit, func(t *testing.T) {
			st := NewTextFieldState(strings.Repeat("w", 60))
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
			type geometry struct {
				caret, span [4]float32
				index       int
			}
			query := func(session uint64) geometry {
				var g geometry
				g.caret[0], g.caret[1], g.caret[2], g.caret[3], _ = hc.win.imeTextRectFor(session, 65, 65)
				g.span[0], g.span[1], g.span[2], g.span[3], _ = hc.win.imeTextRectFor(session, 60, 65)
				g.index = hc.win.imeTextIndexAtFor(session, g.caret[0]-1, g.caret[1]+g.caret[3]/2)
				return g
			}
			var during geometry
			sink := &spyIMECommitSink{}
			sink.onCommit = func(session uint64) { during = query(session) }
			hc.win.setIMECaptureHook(sink)
			edID := focusEditableByID(t, hc, "ed")
			hc.win.sendPreedit("nihao", 5)
			hc.Frame()
			if scroll := hc.win.pipeline.tree.arena.resolve(edID).cold.editable.preedit.committedScrollX; scroll < 100 {
				t.Fatalf("setup scroll = %v", scroll)
			}
			before := query(hc.win.ime.session.id)
			if exit == "hide" {
				hc.win.hide()
			} else {
				hc.win.setActive(false)
			}
			field := imeFieldGeometryForTest(hc, edID)
			if len(sink.commitSessions) != 1 || during != before || during.index != 65 || during.caret[0] > field.X+field.Width {
				t.Fatalf("commits=%d during=%+v before=%+v field=%+v", len(sink.commitSessions), during, before, field)
			}
		})
	}
}

// P2-1: events without a session are rejected whether or not they would be
// queued, and an ineligible target is left untouched before any side effect.
func TestIMEIneligibleInputHasNoSideEffects(t *testing.T) {
	st := NewTextFieldState("hello")
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine(), ReadOnly: true}).ID("ed").Style(imeFieldStyle()), 260, 100)
	focusEditableByID(t, hc, "ed")
	want := st.PeekSelection()
	for _, queued := range []bool{false, true} {
		if queued {
			hc.win.pipeline.enqueuePostEvent(func() {})
		}
		hc.win.sendSelectText(1, 3)
		hc.SettleSync()
		if hc.win.ime.session.id != 0 || st.PeekSelection() != want {
			t.Fatalf("queued=%v: session=%d selection=%+v, want %+v", queued, hc.win.ime.session.id, st.PeekSelection(), want)
		}
	}

	stSecure := NewTextFieldState("pw")
	secure := newIMEHeadless(t, WithSemantics(NewSemantics().Secure(true).Build(),
		EditableText(EditableTextSpec{State: stSecure, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle())), 260, 100)
	reported := 0
	secure.app.OnError(func(err error) {
		if errors.Is(err, errInvalidUTF8Text) {
			reported++
		}
	})
	focusEditableByID(t, secure, "ed")
	pos := Point{X: 10, Y: 10}
	sendEditMouseDown(secure, pos, ModifierNone, 1)
	sendEditMouseUp(secure, pos)
	click := secure.win.input.editable.lastClick
	if click.count != 1 || secure.win.ime.session.id == 0 {
		t.Fatalf("setup: click=%+v session=%d", click, secure.win.ime.session.id)
	}
	selection := stSecure.PeekSelection()
	const invalid = "\xff"
	secure.win.sendPreedit(invalid, 1)
	secure.win.sendPreedit("ni", 2)
	secure.win.sendReplaceText(0, 1, invalid)
	secure.win.sendSelectText(0, 1)
	if reported != 0 || secure.win.input.editable.lastClick != click {
		t.Fatalf("ineligible input: reported=%d click=%+v, want %+v", reported, secure.win.input.editable.lastClick, click)
	}
	session := secure.win.ime.session.id
	for _, ev := range []platform.IMECommitEvent{
		{Session: session, FromComposition: true, Text: "ni"},
		{Session: session, FromComposition: true, Text: invalid},
		{Session: session, Text: "a", HasNextPreedit: true, NextPreedit: platform.PreeditEvent{Session: session, Text: invalid}},
		{Session: session, Text: "a", DeleteBefore: 1},
	} {
		secure.win.sendIMECommit(ev)
		if reported != 0 || secure.win.input.editable.lastClick != click {
			t.Fatalf("refused commit %+v: reported=%d click=%+v, want %+v", ev, reported, secure.win.input.editable.lastClick, click)
		}
	}
	if stSecure.PeekText() != "pw" || stSecure.PeekSelection() != selection || secure.win.ime.comp.active {
		t.Fatalf("ineligible input was applied: text=%q sel=%+v", stSecure.PeekText(), stSecure.PeekSelection())
	}
	secure.win.sendIMECommit(platform.IMECommitEvent{Session: session, Text: invalid})
	if reported != 1 || stSecure.PeekText() != "pw" || secure.win.input.editable.lastClick.count != 0 {
		t.Fatalf("acceptable commit: reported=%d text=%q click=%+v", reported, stSecure.PeekText(), secure.win.input.editable.lastClick)
	}
	reported = 0

	stOpen := NewTextFieldState("ab")
	open := newIMEHeadless(t, EditableText(EditableTextSpec{State: stOpen, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	open.app.OnError(func(err error) {
		if errors.Is(err, errInvalidUTF8Text) {
			reported++
		}
	})
	focusEditableByID(t, open, "ed")
	open.win.sendPreedit(invalid, 1)
	open.win.sendReplaceText(0, 1, invalid)
	if reported != 2 || stOpen.PeekText() != "ab" || open.win.ime.comp.active {
		t.Fatalf("eligible target: reported=%d text=%q", reported, stOpen.PeekText())
	}

	// A target that stopped publishing text drops its composition, nothing else.
	sendEditMouseDown(open, pos, ModifierNone, 1)
	sendEditMouseUp(open, pos)
	open.win.sendPreedit("ni", 2)
	open.Frame()
	click = editableClickRecord{targetID: open.win.focus.nodeID, state: stOpen, count: 1}
	open.win.input.editable.lastClick = click
	spec := &open.win.pipeline.tree.arena.resolve(open.win.focus.nodeID).cold.editable.spec
	spec.ReadOnly = true
	open.win.sendIMECommit(platform.IMECommitEvent{Session: open.win.ime.session.id, FromComposition: true, Text: invalid})
	spec.ReadOnly = false
	if reported != 2 || stOpen.PeekText() != "ab" || open.win.ime.comp.active || open.win.input.editable.lastClick != click {
		t.Fatalf("unpublishable target: reported=%d text=%q comp=%v click=%+v", reported, stOpen.PeekText(),
			open.win.ime.comp.active, open.win.input.editable.lastClick)
	}
	assertSettledOracle(t, open, "after dropped composition")
}

// P2-2: a pure selection move is queryable at its new scroll offset before the
// next frame, straight from the laid out paragraph.
func TestIMEQueryFollowsSelectionBeforeFrame(t *testing.T) {
	st := NewTextFieldState(strings.Repeat("w", 60))
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	edID := focusEditableByID(t, hc, "ed")
	field := imeFieldGeometryForTest(hc, edID)
	for _, offset := range []int{0, 60, 30} {
		st.SetSelection(CollapsedSelection(offset))
		before, ok := hc.win.imeAnchorRect()
		if !ok || before.X < field.X || before.X > field.X+field.Width || hc.win.ime.queryCache.valid {
			t.Fatalf("offset %d: anchor=%+v ok=%v cached=%v, want inside %+v", offset, before, ok, hc.win.ime.queryCache.valid, field)
		}
		hc.Frame()
		assertFrameOracle(t, hc, "selection frame")
		if after, _ := hc.win.imeAnchorRect(); after != before {
			t.Fatalf("offset %d: query %+v and frame %+v disagree", offset, before, after)
		}
	}

	// A cleared preedit leaves the scroll committed before its selection moved.
	st.SetSelection(CollapsedSelection(60))
	hc.Frame()
	st.SetSelection(CollapsedSelection(0))
	hc.win.sendPreedit("ni", 2)
	hc.Frame()
	hc.win.sendPreedit("", 0)
	cleared, ok := hc.win.imeAnchorRect()
	hc.Frame()
	assertFrameOracle(t, hc, "cleared preedit frame")
	if after, _ := hc.win.imeAnchorRect(); !ok || cleared != after || cleared.X < field.X {
		t.Fatalf("cleared preedit: query %+v (ok=%v) and frame %+v disagree", cleared, ok, after)
	}

	// A query from a paint callback reads the scroll that same frame paints.
	for _, preedit := range []string{"", "nihao"} {
		t.Run(fmt.Sprintf("paint_callback/preedit=%q", preedit), func(t *testing.T) {
			st := NewTextFieldState(strings.Repeat("w", 60))
			var hc *headlessCore
			var during []Rect
			hc = newIMEHeadless(t, Column(
				EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()),
				Canvas(func(*Painter) {
					if hc != nil {
						anchor, _ := hc.win.imeAnchorRect()
						during = append(during, anchor)
					}
				}).Style(NewStyle().Width(10).Height(10).Build()),
			), 260, 100)
			edID := focusEditableByID(t, hc, "ed")
			if preedit == "" {
				st.SetSelection(CollapsedSelection(0))
			} else {
				hc.win.sendPreedit(preedit, len(preedit))
			}
			during = nil
			hc.Frame()
			assertFrameOracle(t, hc, "paint callback frame")
			after, ok := hc.win.imeAnchorRect()
			caret, painted := findCaretQuadInBox(hc.win.pipeline.render.presentedScene(), imeFieldGeometryForTest(hc, edID))
			if !ok || !painted || len(during) == 0 || caret.Bounds.X != after.X {
				t.Fatalf("callbacks=%d caret=%+v (painted=%v) anchor=%+v (ok=%v)", len(during), caret.Bounds, painted, after, ok)
			}
			for _, anchor := range during {
				if anchor != after {
					t.Fatalf("paint callback read %+v, the frame painted %+v", anchor, after)
				}
			}
		})
	}

	assertInside := func(where string, x float32) {
		t.Helper()
		if x < field.X || x > field.X+field.Width {
			t.Fatalf("%s: x=%v outside %+v", where, x, field)
		}
	}

	// The frame that grants focus resolved the field before it was focused.
	first := newIMEHeadless(t, EditableText(EditableTextSpec{State: NewTextFieldState(strings.Repeat("w", 60)), LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	sink := &spyIMESink{}
	first.win.setIMECaptureHook(sink)
	firstID, err := first.win.pipeline.tree.lookupByID("ed")
	if err != nil {
		t.Fatal(err)
	}
	first.Focus(uint64(firstID))
	first.Frame()
	if len(sink.sets) == 0 || sink.sets[len(sink.sets)-1] == nil {
		t.Fatalf("focus frame published %v", sink.sets)
	}
	published := sink.sets[len(sink.sets)-1].CaretX
	anchor, _ := first.win.imeAnchorRect()
	assertInside("published caret", published)
	if anchor.X != published {
		t.Fatalf("anchor %v and published caret %v disagree", anchor.X, published)
	}
	first.Frame()
	if next, _ := first.win.imeAnchorRect(); next != anchor {
		t.Fatalf("focus frame anchor %+v, next frame %+v", anchor, next)
	}

	// A reactivated window has not framed its scrolled field yet.
	first.win.setActive(false)
	first.Frame()
	first.win.setActive(true)
	query := func() (anchor Rect, caretX float32) {
		t.Helper()
		anchor, ok := first.win.imeAnchorRect()
		x, _, _, _, rectOK := first.win.imeTextRect(60, 60)
		if !ok || !rectOK {
			t.Fatalf("query failed: anchor=%v rect=%v", ok, rectOK)
		}
		return anchor, x
	}
	beforeAnchor, beforeX := query()
	assertInside("reactivated anchor", beforeAnchor.X)
	assertInside("reactivated text rect", beforeX)
	first.Frame()
	if afterAnchor, afterX := query(); afterAnchor != beforeAnchor || afterX != beforeX {
		t.Fatalf("reactivated query %+v/%v, next frame %+v/%v", beforeAnchor, beforeX, afterAnchor, afterX)
	}

	// Without cache writes a query falls back to the layout of an older key.
	tree := first.win.pipeline.tree
	node := tree.arena.resolve(firstID)
	first.app.SetTextScaleRange(2, 2)
	node.cold.editable.state.SetSelection(CollapsedSelection(0))
	geom, ok := imeFieldGeometryOf(tree, node)
	if !ok || node.cold.editable.layoutKey.env == first.win.pipeline.textLayoutEnv(false) {
		t.Fatalf("setup: geometry=%v, layout key is still current", ok)
	}
	stale, ok := first.win.computeCaretBox(tree, node, geom, false)
	if !ok || first.win.ime.queryCache.valid {
		t.Fatalf("fallback query: ok=%v cached=%v", ok, first.win.ime.queryCache.valid)
	}
	assertInside("fallback caret", stale.X)
}

// P2-3: resolving a composing single-line field without fonts is a no-op.
func TestIMESingleLinePreeditWithoutFonts(t *testing.T) {
	hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: NewTextFieldState("a"), LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()), 260, 100)
	node := hc.win.pipeline.tree.arena.resolve(focusEditableByID(t, hc, "ed"))
	hc.win.sendPreedit("ni", 2)
	fonts := hc.win.pipeline.fonts
	hc.win.pipeline.fonts = nil
	hc.win.pipeline.resolveSingleEditable(node, 1)
	hc.win.pipeline.fonts = fonts
	if node.cold.editable.preedit != nil {
		t.Fatal("preedit laid out without fonts")
	}
	node.cold.editable.resolved = false
	hc.Frame()
	if node.cold.editable.preedit == nil {
		t.Fatal("preedit missing once fonts are back")
	}
	assertSettledOracle(t, hc, "after fonts return")
}

// P2-4: IME host configuration obeys the same write phases as window state.
func TestIMEHostConfigRejectsReadOnlyPhases(t *testing.T) {
	var win *Window
	var got []string
	hc := newIMEHeadless(t, Func(func(*Cx) Element {
		if win != nil && got == nil {
			for _, write := range []func(){
				func() { win.setCommitCompositionOnBlur(false) },
				func() { win.setIMECaptureHook(&spyIMESink{}) },
			} {
				func() {
					defer func() {
						if err, ok := recover().(lifecyclePhaseError); ok {
							got = append(got, err.op)
						}
					}()
					write()
				}()
			}
		}
		return Div()
	}), 100, 100)
	win = hc.win
	win.pipeline.tree.markDirty(win.pipeline.tree.rootNode(), dirtyReconcile)
	hc.Frame()
	if want := []string{"Window.setCommitCompositionOnBlur", "Window.setIMECaptureHook"}; !slices.Equal(got, want) {
		t.Fatalf("rejected writes = %v, want %v", got, want)
	}
	if win.ime.host.commitOnBlurSet || win.ime.host.sink != nil {
		t.Fatal("a rejected write changed the host state")
	}
}

// P2-6: the click that commits a composition lands where the committed text is
// drawn, even when the filter rewrote it or its preedit was never laid out, and
// leaves the committed scroll to the frame that publishes it.
func TestIMECommitClickHitsCommittedText(t *testing.T) {
	reverse := func(change TextEditChange) (string, TextSelection, bool) {
		return strings.Replace(change.NewText, "hello", "olleh", 1), change.NewSelection, true
	}
	shrink := func(change TextEditChange) (string, TextSelection, bool) {
		if len(change.NewText) <= 31 {
			return change.NewText, change.NewSelection, true
		}
		return change.NewText[:31], CollapsedSelection(31), true
	}
	long := strings.Repeat("w", 60)
	type clickCase struct {
		name   string
		text   string
		limits LineLimits
		filter InputFilter
		framed bool
		want   string
	}
	type clicks struct {
		committing, jittered, later TextSelection
		onScreen                    int
	}
	run := func(t *testing.T, tc clickCase) (got clicks) {
		t.Helper()
		st := NewTextFieldState(tc.text)
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: tc.limits, InputFilter: tc.filter}).ID("ed").
			Style(NewStyle().Width(200).Height(60).Build()), 260, 100)
		edID := focusEditableByID(t, hc, "ed")
		field := imeFieldGeometryForTest(hc, edID)
		ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
		hc.win.sendPreedit("hello", 5)
		if tc.framed {
			hc.Frame()
		}
		pos := Point{X: field.X + 14, Y: field.Y + 6}
		got.onScreen = hc.win.imeTextIndexAtFor(hc.win.ime.session.id, pos.X, pos.Y)
		scroll := ec.committedScrollX
		sendEditMouseDown(hc, pos, ModifierNone, 1)
		got.committing = st.PeekSelection()
		if ec.committedScrollX != scroll {
			t.Fatalf("press published scroll %v over %v", ec.committedScrollX, scroll)
		}
		sendEditMouseMove(hc, Point{X: pos.X + 1, Y: pos.Y})
		got.jittered = st.PeekSelection()
		sendEditMouseUp(hc, pos)
		hc.SettleSync()
		hc.Advance(5 * time.Second)
		sendEditMouseDown(hc, pos, ModifierNone, 1)
		sendEditMouseUp(hc, pos)
		got.later = st.PeekSelection()
		if st.PeekText() != tc.want || got.committing.Focus == 0 || got.committing.Focus == len(tc.want) {
			t.Fatalf("text=%q: committing click selected %+v", st.PeekText(), got.committing)
		}
		assertSettledOracle(t, hc, "after clicks")
		return got
	}
	for _, tc := range []clickCase{
		{"single/filter", "", SingleLine(), reverse, true, "olleh"},
		{"single/filter_shrink_scrolled", strings.Repeat("w", 30) + strings.Repeat("1", 40), SingleLine(), shrink, true, strings.Repeat("w", 30) + "1"},
		{"single/unframed", "", SingleLine(), nil, false, "hello"},
		{"multi/filter", "", MultiLine(2, 3), reverse, true, "olleh"},
		{"multi/unframed", "", MultiLine(2, 3), nil, false, "hello"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, tc)
			if got.later != got.committing || got.jittered != got.committing {
				t.Fatalf("committing click selected %+v, a jitter %+v, a later click %+v", got.committing, got.jittered, got.later)
			}
			if got.committing.Focus > 15 {
				t.Fatalf("a click at the left edge selected %+v", got.committing)
			}
		})
	}

	// A rewrite that keeps every advance is indistinguishable from no rewrite:
	// the press hits the glyph on screen, and the next frame scrolls from the
	// offset committed before the composition either way.
	t.Run("single/filter_scrolled", func(t *testing.T) {
		got := run(t, clickCase{"", long, SingleLine(), reverse, true, long + "olleh"})
		plain := run(t, clickCase{"", long, SingleLine(), nil, true, long + "hello"})
		if got.committing.Focus != got.onScreen || got.committing != plain.committing || got.later != plain.later {
			t.Fatalf("filtered commit %+v, unfiltered commit %+v", got, plain)
		}
		if got.jittered != got.committing || got.jittered != plain.jittered {
			t.Fatalf("filtered jitter %+v, unfiltered jitter %+v, commit %+v", got.jittered, plain.jittered, got.committing)
		}
	})

	// The press that commits keeps the preedit scroll on screen for its whole
	// gesture, so until a frame publishes another one a jitter stays on the
	// pressed glyph and a second press counts only while the glyphs stayed put.
	for _, tc := range []struct {
		name, text, preedit string
		filter              InputFilter
		wantWord            bool
	}{
		{"wide_preedit_over_short_base", "a ", strings.Repeat("hello ", 12), reverse, false},
		{"wide_preedit_over_short_base/unfiltered", "a ", strings.Repeat("hello ", 12), nil, false},
		{"document_shrunk_under_scroll", strings.Repeat("w", 30) + strings.Repeat("1", 40), "hello", shrink, true},
	} {
		t.Run("single/press_scroll/"+tc.name, func(t *testing.T) {
			st := NewTextFieldState(tc.text)
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine(), InputFilter: tc.filter}).ID("ed").Style(imeFieldStyle()), 260, 100)
			edID := focusEditableByID(t, hc, "ed")
			ec := hc.win.pipeline.tree.arena.resolve(edID).cold.editable
			field := imeFieldGeometryForTest(hc, edID)
			hc.win.sendPreedit(tc.preedit, len(tc.preedit))
			hc.Frame()
			scroll := ec.committedScrollX
			if (scroll == 0) != (len(tc.text) < 10) || ec.preedit.committedScrollX < 100 {
				t.Fatalf("setup: committed scroll %v, preedit scroll %v", scroll, ec.preedit.committedScrollX)
			}
			pos := Point{X: field.X + 14, Y: field.Y + 6}
			sendEditMouseDown(hc, pos, ModifierNone, 1)
			pressed := st.PeekSelection()
			sendEditMouseMove(hc, Point{X: pos.X + 1, Y: pos.Y})
			if jittered := st.PeekSelection(); jittered != pressed || ec.committedScrollX != scroll {
				t.Fatalf("press %+v, jitter %+v, committed scroll %v -> %v", pressed, jittered, scroll, ec.committedScrollX)
			}
			if clicks := hc.win.input.editable.lastClick.count; clicks != 1 || !hc.win.input.editable.drag.active {
				t.Fatalf("jitter dropped the gesture: clicks=%d", clicks)
			}
			sendEditMouseUp(hc, pos)
			sendEditMouseDown(hc, pos, ModifierNone, 2)
			if word := !st.PeekSelection().Collapsed(); word != tc.wantWord {
				t.Fatalf("second press selected %+v, want a word: %v", st.PeekSelection(), tc.wantWord)
			}
			sendEditMouseUp(hc, pos)
			assertSettledOracle(t, hc, "after double click")
		})
	}

	// Once a frame publishes the settled scroll, the gesture follows it.
	t.Run("single/press_scroll/frame_ends_override", func(t *testing.T) {
		st := NewTextFieldState("a ")
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: SingleLine(), InputFilter: reverse}).ID("ed").Style(imeFieldStyle()), 260, 100)
		edID := focusEditableByID(t, hc, "ed")
		field := imeFieldGeometryForTest(hc, edID)
		preedit := strings.Repeat("hello ", 12)
		hc.win.sendPreedit(preedit, len(preedit))
		hc.Frame()
		pos := Point{X: field.X + 14, Y: field.Y + 6}
		sendEditMouseDown(hc, pos, ModifierNone, 1)
		if !hc.win.input.editable.drag.hasScrollXOverride {
			t.Fatal("press did not keep the preedit scroll")
		}
		hc.Frame()
		if hc.win.input.editable.drag.hasScrollXOverride || !hc.win.input.editable.drag.active {
			t.Fatalf("after a frame: %+v", hc.win.input.editable.drag)
		}
		sendEditMouseMove(hc, Point{X: pos.X + 1, Y: pos.Y})
		want := hc.win.imeTextIndexAtFor(hc.win.ime.session.id, pos.X+1, pos.Y)
		if got := st.PeekSelection().Focus; got != want {
			t.Fatalf("drag after a frame reached %d, the glyph on screen is %d", got, want)
		}
		sendEditMouseUp(hc, pos)
		assertSettledOracle(t, hc, "after drag")
	})

	// SetText discards the preedit, and with it the scroll that preedit was
	// presented at, whether it runs before the press or from its own handler.
	for _, during := range []bool{false, true} {
		t.Run(fmt.Sprintf("single/set_text_drops_preedit/during_press=%v", during), func(t *testing.T) {
			press := func(composing bool) TextSelection {
				st := NewTextFieldState(long)
				replace := func() { st.SetText(strings.Repeat("1", 80)) }
				armed := false
				hc := newIMEHeadless(t, Div(EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle())).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if armed && ev.Phase == PointerDown {
							replace()
						}
						return false
					}), 260, 100)
				edID := focusEditableByID(t, hc, "ed")
				if composing {
					hc.win.sendPreedit("hello", 5)
					hc.Frame()
				}
				if armed = during; !armed {
					replace()
				}
				field := imeFieldGeometryForTest(hc, edID)
				sendEditMouseDown(hc, Point{X: field.X + 14, Y: field.Y + 6}, ModifierNone, 1)
				return st.PeekSelection()
			}
			if got, want := press(true), press(false); got != want || got.Focus == 0 || got.Focus == 80 {
				t.Fatalf("click after a discarded preedit selected %+v, without one %+v", got, want)
			}
		})
	}
}

// P1-3: a press or wheel that arrives before the frame of a multi-line preedit
// change acts on the scroll range of the document as it is now.
func TestIMEDiscreteInputSettlesPreeditLayout(t *testing.T) {
	lines := strings.TrimSuffix(strings.Repeat("ni\n", 8), "\n")
	setup := func(t *testing.T, doc string) (*TextFieldState, *headlessCore, *scrollCold, Rect) {
		t.Helper()
		st := NewTextFieldState(doc)
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: MultiLine(3, 3)}).ID("ed").
			Style(NewStyle().Width(200).Build()), 260, 140)
		edID := focusEditableByID(t, hc, "ed")
		return st, hc, hc.win.pipeline.tree.arena.resolve(edID).scrollCold(), imeFieldGeometryForTest(hc, edID)
	}

	t.Run("press_after_cancel", func(t *testing.T) {
		st, hc, sc, field := setup(t, "aaaa\nbbbb")
		hc.win.sendPreedit(lines, len(lines))
		hc.Frame()
		hc.win.sendWheel(WheelEvent{Position: Point{X: field.X + 5, Y: field.Y + 5}, Delta: Point{Y: 100}})
		hc.Frame()
		if sc.offset.Y == 0 {
			t.Fatal("setup: the wheel did not scroll the preedit")
		}
		hc.win.sendPreedit("", 0)
		sendEditMouseDown(hc, Point{X: field.X + 2, Y: field.Y + 4}, ModifierNone, 1)
		if got := st.PeekSelection(); got != CollapsedSelection(0) || sc.offset.Y != 0 {
			t.Fatalf("press on the first line selected %+v at offset %v", got, sc.offset.Y)
		}
		sendEditMouseUp(hc, Point{X: field.X + 2, Y: field.Y + 4})
		assertSettledOracle(t, hc, "after press")
	})

	t.Run("wheel_after_growth", func(t *testing.T) {
		_, hc, sc, field := setup(t, "a")
		hc.win.sendPreedit(lines, 0)
		if sc.max.Y != 0 {
			t.Fatalf("setup: scroll range %v before the preedit was laid out", sc.max.Y)
		}
		hc.win.sendWheel(WheelEvent{Position: Point{X: field.X + 5, Y: field.Y + 5}, Delta: Point{Y: 10}})
		if sc.offset.Y <= 0 {
			t.Fatalf("wheel over the grown preedit left offset %v (max %v)", sc.offset.Y, sc.max.Y)
		}
		if hc.win.pipeline.tree.imeNeedsResolve || !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatalf("after the logical flush: needsResolve=%v, paint pending=%v",
				hc.win.pipeline.tree.imeNeedsResolve, hc.win.pipeline.hasUnsettledFrameWork())
		}
		assertSettledOracle(t, hc, "after wheel")
	})
}

// Native Hide and Activate wait for the outermost lifecycle convergence, so a
// callback that closes or re-targets the window never leaks an intermediate
// request, and a panic drops the request it interrupted.
func TestIMENativeWindowOpFollowsOutermostConvergence(t *testing.T) {
	outsideDismiss := func(onDismiss func()) Element {
		return Overlay(OverlaySpec{
			Position:              &Point{X: 10, Y: 60},
			DismissOnOutsideClick: true,
			OnDismiss:             func(*Cx) { onDismiss() },
			Content:               func(*Cx) Element { return Div().Style(imeFieldStyle()) },
		})
	}
	field := func() Element {
		return EditableText(EditableTextSpec{State: NewTextFieldState(""), LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle())
	}

	t.Run("hide_closed_by_dismiss", func(t *testing.T) {
		var win *Window
		root := Column(field(), outsideDismiss(func() { win.Close() }))
		runIMERealWindow(t, WindowOptions{}, root, func(w *Window, native *imeSpyRealWindow) {
			win = w
			w.Hide()
			if !w.Closed() || native.closeCnt != 1 || native.hideCnt != 0 {
				t.Fatalf("closed=%v native Close x%d Hide x%d, want closed once and never hidden", w.Closed(), native.closeCnt, native.hideCnt)
			}
		})
	})

	t.Run("activate_closed_by_post_event", func(t *testing.T) {
		runIMERealWindow(t, WindowOptions{}, field(), func(w *Window, native *imeSpyRealWindow) {
			w.Hide()
			raised := native.activateCnt
			w.pipeline.enqueuePostEvent(w.Close)
			w.Activate()
			if !w.Closed() || native.closeCnt != 1 || native.activateCnt != raised {
				t.Fatalf("closed=%v native Close x%d Activate x%d, want closed once and never raised", w.Closed(), native.closeCnt, native.activateCnt-raised)
			}
		})
	})

	t.Run("dismiss_activates_then_hides", func(t *testing.T) {
		var win *Window
		var order []string
		root := Column(
			field(),
			outsideDismiss(func() { order = append(order, "hide"); win.Hide() }),
			outsideDismiss(func() { order = append(order, "activate"); win.Activate() }),
		)
		runIMERealWindow(t, WindowOptions{}, root, func(w *Window, native *imeSpyRealWindow) {
			win = w
			raised := native.activateCnt
			w.Hide()
			if want := []string{"activate", "hide"}; !slices.Equal(order, want) {
				t.Fatalf("dismiss order = %v, want %v", order, want)
			}
			if !w.hidden || native.hideCnt != 1 || native.activateCnt != raised {
				t.Fatalf("hidden=%v native Hide x%d Activate x%d, want one Hide only", w.hidden, native.hideCnt, native.activateCnt-raised)
			}
		})
	})

	// White-box: no public path flushes at the outermost level while the host is
	// closing and the core is still open, so the guard is exercised directly.
	t.Run("closing_host_drops_request", func(t *testing.T) {
		runIMERealWindow(t, WindowOptions{}, field(), func(w *Window, native *imeSpyRealWindow) {
			raised := native.activateCnt
			w.ime.pendingActivate = true
			w.host.state = realWinClosing
			w.flushNativeLifecycle()
			w.host.state = realWinOpen
			if native.activateCnt != raised || w.ime.pendingActivate {
				t.Fatalf("native Activate x%d pendingActivate=%v, want the request dropped", native.activateCnt-raised, w.ime.pendingActivate)
			}
		})
	})

	t.Run("activate_panic", func(t *testing.T) {
		runIMERealWindow(t, WindowOptions{}, field(), func(w *Window, native *imeSpyRealWindow) {
			w.Hide()
			raised := native.activateCnt
			w.pipeline.enqueuePostEvent(func() { panic("post event") })
			assertPanics(t, "Activate", w.Activate)
			native.h.FocusChanged(false)
			if w.Active() || native.activateCnt != raised {
				t.Fatalf("after focus loss: active=%v native Activate x%d", w.Active(), native.activateCnt-raised)
			}
		})
	})

	t.Run("headless_activate_panic", func(t *testing.T) {
		hc := newIMEHeadless(t, field(), 260, 100)
		hc.win.Hide()
		hc.win.pipeline.enqueuePostEvent(func() { panic("post event") })
		assertPanics(t, "Activate", hc.win.Activate)
		hc.win.setActive(false)
		if hc.win.Active() {
			t.Fatal("the interrupted Activate reactivated the window")
		}
	})

	t.Run("hide_panic", func(t *testing.T) {
		root := Column(field(), outsideDismiss(func() { panic("dismiss") }))
		runIMERealWindow(t, WindowOptions{}, root, func(w *Window, native *imeSpyRealWindow) {
			assertPanics(t, "Hide", w.Hide)
			hides := native.hideCnt
			native.h.FocusChanged(false)
			if w.Active() || native.hideCnt != hides {
				t.Fatalf("after focus loss: active=%v native Hide x%d", w.Active(), native.hideCnt-hides)
			}
		})
	})

	t.Run("headless_deactivate_wins_over_activate", func(t *testing.T) {
		st := NewTextFieldState("")
		var win *Window
		var order []string
		hc := newIMEHeadless(t, EditableText(EditableTextSpec{
			State:             st,
			LineLimits:        SingleLine(),
			OnChange:          func(*Cx, string) { order = append(order, "activate"); win.Activate() },
			OnSelectionChange: func(*Cx, TextSelection) { order = append(order, "deactivate"); win.setActive(false) },
		}).ID("ed").Style(imeFieldStyle()), 260, 100)
		win = hc.win
		focusEditableByID(t, hc, "ed")
		win.sendPreedit("ni", 2)
		order = nil
		win.setActive(false)
		if want := []string{"activate", "deactivate"}; !slices.Equal(order, want) {
			t.Fatalf("callback order = %v, want %v", order, want)
		}
		if st.PeekText() != "ni" || win.Active() || win.hidden {
			t.Fatalf("text=%q active=%v hidden=%v, want committed, inactive, and visible", st.PeekText(), win.Active(), win.hidden)
		}
	})
}
