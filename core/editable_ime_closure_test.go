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
		"set_value": {func(hc *headlessCore, value string) { hc.PerformAction("ed", "set_value", value) }, "new"},
		"text":      {func(hc *headlessCore, value string) { hc.win.sendText(value) }, "basenew"},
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
}

// P1-5: visibility requested from a composition callback wins over the exit in
// progress, and the native window follows the visibility the core settles on.
func TestIMEReentrantVisibilityKeepsNativeInSync(t *testing.T) {
	cases := map[string]struct {
		exit       func(w *Window, native *imeSpyRealWindow)
		reenter    func(w *Window)
		wantHidden bool
		wantHide   bool
		wantRaise  int
	}{
		"hide_then_activate": {
			exit:      func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:   func(w *Window) { w.Activate() },
			wantRaise: 1,
		},
		"hide_then_hide": {
			exit:       func(w *Window, _ *imeSpyRealWindow) { w.Hide() },
			reenter:    func(w *Window) { w.Hide() },
			wantHidden: true,
			wantHide:   true,
		},
		"deactivate_then_hide": {
			exit:       func(_ *Window, native *imeSpyRealWindow) { native.h.FocusChanged(false) },
			reenter:    func(w *Window) { w.Hide() },
			wantHidden: true,
			wantHide:   true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st := NewTextFieldState("")
			var win *Window
			field := EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange:   func(*Cx, string) { tc.reenter(win) },
			}).ID("ed").Style(imeFieldStyle())
			runIMERealWindow(t, WindowOptions{}, field, func(w *Window, native *imeSpyRealWindow) {
				win = w
				w.sendPreedit("ni", 2)
				raised := native.activateCnt
				tc.exit(w, native)
				if st.PeekText() != "ni" || w.hidden != tc.wantHidden || w.Visible() == tc.wantHidden {
					t.Fatalf("text=%q hidden=%v, want hidden=%v", st.PeekText(), w.hidden, tc.wantHidden)
				}
				if (native.hideCnt > 0) != tc.wantHide || native.activateCnt-raised != tc.wantRaise {
					t.Fatalf("native Hide x%d Activate x%d, want hide=%v activate=%d",
						native.hideCnt, native.activateCnt-raised, tc.wantHide, tc.wantRaise)
				}
			})
		})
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
	if stSecure.PeekText() != "pw" || stSecure.PeekSelection() != selection || secure.win.ime.comp.active {
		t.Fatalf("ineligible input was applied: text=%q sel=%+v", stSecure.PeekText(), stSecure.PeekSelection())
	}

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
// drawn, even when the filter rewrote it or its preedit was never laid out.
func TestIMECommitClickHitsCommittedText(t *testing.T) {
	reverse := func(change TextEditChange) (string, TextSelection, bool) {
		return strings.Replace(change.NewText, "hello", "olleh", 1), change.NewSelection, true
	}
	long := strings.Repeat("w", 60)
	cases := []struct {
		name   string
		text   string
		limits LineLimits
		filter InputFilter
		framed bool
		want   string
	}{
		{"single/filter", "", SingleLine(), reverse, true, "olleh"},
		{"single/filter_scrolled", long, SingleLine(), reverse, true, long + "olleh"},
		{"single/unframed", "", SingleLine(), nil, false, "hello"},
		{"multi/filter", "", MultiLine(2, 3), reverse, true, "olleh"},
		{"multi/unframed", "", MultiLine(2, 3), nil, false, "hello"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := NewTextFieldState(tc.text)
			hc := newIMEHeadless(t, EditableText(EditableTextSpec{State: st, LineLimits: tc.limits, InputFilter: tc.filter}).ID("ed").
				Style(NewStyle().Width(200).Height(60).Build()), 260, 100)
			field := imeFieldGeometryForTest(hc, focusEditableByID(t, hc, "ed"))
			hc.win.sendPreedit("hello", 5)
			if tc.framed {
				hc.Frame()
			}
			pos := Point{X: field.X + 14, Y: field.Y + 6}
			// The rewrite keeps every advance, so a framed preedit already shows the target.
			onScreen := hc.win.imeTextIndexAtFor(hc.win.ime.session.id, pos.X, pos.Y)
			sendEditMouseDown(hc, pos, ModifierNone, 1)
			sendEditMouseUp(hc, pos)
			got := st.PeekSelection()
			hc.SettleSync()
			hc.Advance(5 * time.Second)
			sendEditMouseDown(hc, pos, ModifierNone, 1)
			sendEditMouseUp(hc, pos)
			if want := st.PeekSelection(); st.PeekText() != tc.want || got != want || got.Focus == 0 || got.Focus == len(tc.want) {
				t.Fatalf("text=%q: committing click selected %+v, a later click %+v", st.PeekText(), got, want)
			}
			if tc.text != "" && got.Focus != onScreen {
				t.Fatalf("committing click selected %+v, screen showed %d", got, onScreen)
			}
			assertSettledOracle(t, hc, "after clicks")
		})
	}
}
