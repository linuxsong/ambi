package core

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestActionCatalogNilClosedAndLazySafety(t *testing.T) {
	t.Parallel()

	var nilApp *App
	if nilApp.lookupAction("a") != nil {
		t.Fatal("nil App.lookupAction must return nil")
	}
	if nilApp.unchangedSourceAction(actionSkip{bindings: true}, NewAction("a", Read).meta) {
		t.Fatal("nil App.unchangedSourceAction must return false")
	}

	var nilHandle *appBridgeHandle
	if got := nilHandle.AgentActionsUpTo(corebridge.AgentCapSensitive); got != nil {
		t.Fatalf("nil handle AgentActionsUpTo = %v, want nil", got)
	}
	if _, ok := nilHandle.AgentLookupAction("a"); ok {
		t.Fatal("nil handle AgentLookupAction must return false")
	}

	app := NewApp()
	h := app.newBridgeHandle().(*appBridgeHandle)
	if got := h.AgentActionsUpTo(corebridge.AgentCapSensitive); got != nil {
		t.Fatalf("lazy empty AgentActionsUpTo = %v, want nil", got)
	}
	if _, ok := h.AgentLookupAction("a"); ok {
		t.Fatal("lazy empty AgentLookupAction must return false")
	}
	if app.actions != nil {
		t.Fatal("AgentActionCatalog queries must not allocate lazy app.actions")
	}

	aRead := NewAction("z.read", Read)
	aInteract := NewAction("m.interact", Interact)
	aMutate := NewActionOf[int]("a.mutate", Mutate)
	aSensitive := NewAction("b.sensitive", Sensitive)
	aUnknown := NewAction("c.unknown", Capability(99))
	app.RegisterActions(aRead, aInteract, aMutate, aSensitive, aUnknown)

	// Verify capability filtering, unknown clamping to Sensitive, and lexicographic sort.
	gotMut := h.AgentActionsUpTo(corebridge.AgentCapMutate)
	wantNames := []string{"a.mutate", "m.interact", "z.read"}
	if len(gotMut) != len(wantNames) {
		t.Fatalf("AgentActionsUpTo(Mutate) = %+v, want names %v", gotMut, wantNames)
	}
	for i, w := range wantNames {
		if gotMut[i].Name != w {
			t.Fatalf("gotMut[%d].Name = %q, want %q", i, gotMut[i].Name, w)
		}
	}
	if !gotMut[0].HasArg || gotMut[0].Capability != corebridge.AgentCapMutate {
		t.Fatalf("a.mutate info mismatch: %+v", gotMut[0])
	}
	if gotMut[1].HasArg || gotMut[1].Capability != corebridge.AgentCapInteract {
		t.Fatalf("m.interact info mismatch: %+v", gotMut[1])
	}
	if gotMut[2].HasArg || gotMut[2].Capability != corebridge.AgentCapRead {
		t.Fatalf("z.read info mismatch: %+v", gotMut[2])
	}
	gotMut[0].Name = "tampered"
	if info, ok := h.AgentLookupAction("a.mutate"); !ok || info.Name != "a.mutate" {
		t.Fatalf("AgentActionsUpTo must return fresh slice; lookup = (%+v, %v)", info, ok)
	}
	if info, ok := h.AgentLookupAction("c.unknown"); !ok || info.Capability != corebridge.AgentCapSensitive {
		t.Fatalf("unknown capability lookup = (%+v, %v), want AgentCapSensitive", info, ok)
	}
	if _, ok := h.AgentLookupAction("missing"); ok {
		t.Fatal("missing lookup must return false")
	}

	app.closeApp()
	if got := h.AgentActionsUpTo(corebridge.AgentCapSensitive); got != nil {
		t.Fatalf("closed app AgentActionsUpTo = %v, want nil", got)
	}
	if _, ok := h.AgentLookupAction("a.mutate"); ok {
		t.Fatal("closed app AgentLookupAction must return false")
	}
}

func TestRegisterActionsPhaseBeforeAliveAndDeferredErrors(t *testing.T) {
	t.Parallel()

	// Closed App in phaseBuild must still panic with lifecyclePhaseError (checkWriteAllowed precedes !isAlive).
	closedBuild := NewApp()
	closedBuild.closeApp()
	func() {
		defer func() {
			r := recover()
			want := lifecyclePhaseError{op: "App.RegisterActions", phase: phaseBuild.String()}
			if r != want {
				t.Fatalf("closed RegisterActions in Build panic = %#v, want %#v", r, want)
			}
		}()
		closedBuild.withPhase(phaseBuild, func() {
			closedBuild.RegisterActions(NewAction("x", Read))
		})
	}()

	// Closed App in phaseIdle is a silent no-op and never revives app.actions.
	closedIdle := NewApp()
	closedIdle.closeApp()
	closedIdle.RegisterActions(NewAction("x", Read))
	if closedIdle.actions != nil {
		t.Fatal("RegisterActions on closed app must not revive app.actions")
	}

	// Deferred batch error reporting: valid entries publish before OnError runs,
	// and closing App inside OnError stops remaining reports without reviving app.actions.
	app := NewApp()
	a1 := NewAction("item.a", Read)
	a2 := NewAction("item.a", Mutate) // conflict #1
	a3 := NewAction("item.b", Interact)
	a4 := NewAction("item.a", Sensitive) // conflict #2
	var sawBBeforeError bool
	var reported int
	app.OnError(func(error) {
		reported++
		if app.lookupAction("item.b") == a3.meta {
			sawBBeforeError = true
		}
		app.closeApp()
	})
	app.RegisterActions(a1, a2, a3, a4)
	if !sawBBeforeError {
		t.Fatal("RegisterActions must publish valid batch entries (item.b) before invoking OnError")
	}
	if reported != 1 {
		t.Fatalf("OnError called %d times after closing App on first error, want 1", reported)
	}
	if app.actions != nil {
		t.Fatal("closing App inside RegisterActions OnError must leave app.actions nil")
	}
}

func TestUnchangedSourceActionOnSetKeyBindings(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()

	a1 := NewAction("doc.sync", Read)
	a2 := NewAction("doc.sync", Mutate)
	a3 := NewAction("doc.sync", Sensitive)
	if err := app.SetKeyBindings(Key("mod-s", a1)); err != nil {
		t.Fatalf("initial SetKeyBindings: %v", err)
	}
	// Real window mounting a2 conflicts with bindings[a1], records an error,
	// yet stays queued in mountedActions for promotion once bindings are cleared.
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:  app,
		Root: Div().Action(a2).Style(NewStyle().Width(40).Height(40).Build()),
	})
	defer hc.Close()
	if len(hc.win.errLedger.entries) != 1 || !strings.Contains(hc.win.errLedger.entries[0].Error(), "conflicting definitions") {
		t.Fatalf("expected 1 cross-source conflict on window mount, got %v", hc.win.errLedger.entries)
	}
	if app.lookupAction("doc.sync") != a1.meta {
		t.Fatalf("bindings a1 should remain active over queued a2, got %v", app.lookupAction("doc.sync"))
	}

	if err := app.SetKeyBindings(Key("mod-s", a1)); err != nil {
		t.Fatalf("A->A SetKeyBindings should be allowed by unchangedSourceAction: %v", err)
	}
	if err := app.SetKeyBindings(Key("mod-s", a3)); err == nil || !strings.Contains(err.Error(), "conflicting definitions") {
		t.Fatalf("A->A3 SetKeyBindings should fail when queued window meta (a2) exists: %v", err)
	}
	// Clearing bindings promotes queued window action a2 without rebuilding the window.
	if err := app.SetKeyBindings(); err != nil {
		t.Fatalf("clear SetKeyBindings: %v", err)
	}
	if app.lookupAction("doc.sync") != a2.meta {
		t.Fatalf("clearing bindings must promote queued a2, got %v", app.lookupAction("doc.sync"))
	}
	// Nil *App PreviewKeyBindings remains safe.
	var nilApp *App
	if got := nilApp.PreviewKeyBindings(Key("mod-s", a1)).KeyBindings(); len(got) != 1 {
		t.Fatalf("nil App PreviewKeyBindings = %+v", got)
	}
}

func TestWindowMountedActionsSyncConflictsAndPromotion(t *testing.T) {
	t.Parallel()

	app := NewApp()
	defer app.closeApp()
	cat := app.newBridgeHandle().(*appBridgeHandle)

	a1 := NewAction("win.save", Mutate)
	a2 := NewAction("win.save", Sensitive)
	a3 := NewAction("win.save", Read)

	// 0-action window keeps mountedActions nil and app.actions nil.
	hc0 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().Style(NewStyle().Width(40).Height(40).Build())})
	defer hc0.Close()
	if hc0.win.mountedActions != nil || app.actions != nil {
		t.Fatalf("0-action window allocated action state: mounted=%v actions=%v", hc0.win.mountedActions, app.actions)
	}

	// Dynamic mode switch: A -> A+B (conflicted, masked, deduped) -> C -> remove last action -> hide/show -> nil root.
	mode := NewState(0)
	hideFlag := NewState(false)
	dynHidden := NewState(false)
	disFlag := NewState(false)
	emptyRoot := NewState(false)
	keepClick := NewState(true)

	root1 := Func(func(cx *Cx) Element {
		if emptyRoot.Get(cx) {
			return nil
		}
		m := mode.Get(cx)
		h := hideFlag.Get(cx)
		dh := dynHidden.Get(cx)
		dis := disFlag.Get(cx)
		kc := keepClick.Get(cx)
		var children []Element
		switch m {
		case 0:
			children = append(children, Div().Action(a1).Disabled(dis))
		case 1:
			// A + B + C: first conflict (B) emits error, third (C) is deduplicated.
			children = append(children,
				Div().Action(a1),
				Div().Action(a2),
				Div().On(a3.Handle(func(*Cx) error { return nil })),
			)
		case 2:
			children = append(children, OnAction(a3.Handle(func(*Cx) error { return nil }), Div()))
		case 3:
			d := Div()
			if kc {
				d = d.OnClick(func(*Cx) {})
			}
			children = append(children, d)
		case 4:
			// Exercise dynamic style hidden transition.
			st := NewStyle().Width(20).Height(20).Hover(NewStyle().Opacity(0.5).Build())
			if dh {
				st = st.Hidden(true)
			}
			children = append(children, Div().Style(st.Build()).Action(a1))
		}
		container := Div(children...).Style(NewStyle().Width(80).Height(80).Build())
		if h {
			container = container.Style(NewStyle().Width(80).Height(80).Hidden(true).Build())
		}
		return container
	})

	hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root1, VerifyIncremental: true, VerifyIncrementalSet: true})
	defer hc1.Close()
	if _, ok := cat.AgentLookupAction("win.save"); !ok || app.lookupAction("win.save") != a1.meta {
		t.Fatalf("expected win.save=a1 after initial mount, got %v", app.lookupAction("win.save"))
	}
	seqA1 := hc1.win.mountedActions["win.save"].seq

	// Disabled node retains mounted action.
	disFlag.Set(true)
	hc1.Frame()
	if app.lookupAction("win.save") != a1.meta {
		t.Fatal("disabled node must keep mounted action registered")
	}
	disFlag.Set(false)
	hc1.Frame()

	// VerifyIncremental oracle must not mutate mountedActions, nextSeq, or active.
	nextSeqBefore := app.actions.nextSeq
	if err := hc1.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
	if app.actions.nextSeq != nextSeqBefore || hc1.win.mountedActions["win.save"].seq != seqA1 || app.lookupAction("win.save") != a1.meta {
		t.Fatalf("VerifyIncremental mutated action state: nextSeq %d->%d seq=%d", nextSeqBefore, app.actions.nextSeq, hc1.win.mountedActions["win.save"].seq)
	}

	// Same-window conflict A+B+C masks win.save, emits exactly 1 error, and never stores conflictedActionMeta.
	mode.Set(1)
	hc1.Frame()
	if app.lookupAction("win.save") != nil {
		t.Fatalf("conflicted action must be masked from active, got %v", app.lookupAction("win.save"))
	}
	if _, exists := hc1.win.mountedActions["win.save"]; exists {
		t.Fatal("conflictedActionMeta must never be stored in w.mountedActions")
	}
	conflictCount := 0
	for _, err := range hc1.win.errLedger.entries {
		if strings.Contains(err.Error(), "conflicting definitions") {
			conflictCount++
		}
	}
	if conflictCount != 1 {
		t.Fatalf("expected 1 deduplicated same-window conflict error, got %d (%v)", conflictCount, hc1.win.errLedger.entries)
	}

	// Converge to C alone (via OnAction wrapper).
	mode.Set(2)
	hc1.Frame()
	if app.lookupAction("win.save") != a3.meta {
		t.Fatalf("expected convergence to a3, got %v", app.lookupAction("win.save"))
	}

	// Static style hidden flip masks action; unhide restores.
	hideFlag.Set(true)
	hc1.Frame()
	if app.lookupAction("win.save") != nil {
		t.Fatal("hidden subtree must remove mounted action")
	}
	hideFlag.Set(false)
	hc1.Frame()
	if app.lookupAction("win.save") != a3.meta {
		t.Fatal("unhidden subtree must restore mounted action")
	}

	// Remove last action while keeping onClick (syncNodeInteract non-nil path).
	mode.Set(3)
	keepClick.Set(true)
	hc1.Frame()
	if app.lookupAction("win.save") != nil {
		t.Fatal("removing last action while keeping onClick must clear active")
	}

	// Dynamic style hidden flip on node with action.
	mode.Set(4)
	dynHidden.Set(false)
	hc1.Frame()
	if app.lookupAction("win.save") != a1.meta {
		t.Fatal("mode 4 visible must mount a1")
	}
	dynHidden.Set(true)
	hc1.Frame()
	if app.lookupAction("win.save") != nil {
		t.Fatal("dynamic hidden transition must mask a1")
	}
	dynHidden.Set(false)
	hc1.Frame()
	if app.lookupAction("win.save") != a1.meta {
		t.Fatal("dynamic unhide transition must restore a1")
	}

	// Empty root (nil) clears mountedActions and active.
	emptyRoot.Set(true)
	hc1.Frame()
	if len(hc1.win.mountedActions) != 0 || app.lookupAction("win.save") != nil {
		t.Fatalf("empty root must clear mountedActions and active: %v %v", hc1.win.mountedActions, app.lookupAction("win.save"))
	}

	// Remount a1, then clear via runSyncFrameBody with nil root returned from root1.
	emptyRoot.Set(false)
	mode.Set(0)
	hc1.Frame()
	emptyRoot.Set(true)
	hc1.win.pipeline.runSyncFrame(root1, 100, 100, 1)
	if len(hc1.win.mountedActions) != 0 || app.lookupAction("win.save") != nil {
		t.Fatal("runSyncFrame(nil) must clear mountedActions and active")
	}
}

func TestWindowActionMultiWindowSeqAndHideShow(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()

	a1 := NewAction("doc.shared", Mutate)
	a2 := NewAction("doc.shared", Read)
	a3 := NewAction("doc.shared", Sensitive)
	hideExtra := NewState(false)

	hc1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().Action(a1).Style(NewStyle().Width(40).Height(40).Build())})
	hc2 := newHeadlessCore(corebridge.HeadlessConfig{
		App: app,
		Root: Func(func(cx *Cx) Element {
			extraStyle := NewStyle().Width(10).Height(10)
			if hideExtra.Get(cx) {
				extraStyle = extraStyle.Hidden(true)
			}
			return Div(Div().Action(a2), Div().Style(extraStyle.Build())).Style(NewStyle().Width(40).Height(40).Build())
		}),
	})
	hc3 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().Action(a3).Style(NewStyle().Width(40).Height(40).Build())})

	seq1 := hc1.win.mountedActions["doc.shared"].seq
	seq2 := hc2.win.mountedActions["doc.shared"].seq
	seq3 := hc3.win.mountedActions["doc.shared"].seq
	if !(seq1 > 0 && seq2 > seq1 && seq3 > seq2) {
		t.Fatalf("expected strictly increasing seqs: seq1=%d seq2=%d seq3=%d", seq1, seq2, seq3)
	}
	if app.lookupAction("doc.shared") != a1.meta {
		t.Fatalf("expected earliest seq window a1 active, got %v", app.lookupAction("doc.shared"))
	}
	if len(hc2.win.errLedger.entries) != 1 || len(hc3.win.errLedger.entries) != 1 {
		t.Fatalf("expected 1 conflict error on queued windows, got w2=%v w3=%v", hc2.win.errLedger.entries, hc3.win.errLedger.entries)
	}

	// Unrelated hidden flip triggers actionsDirty on hc2; sameWindowActions stays idempotent without re-emitting conflict errors.
	hideExtra.Set(true)
	hc2.Frame()
	if len(hc2.win.errLedger.entries) != 1 {
		t.Fatalf("unrelated hidden flip must not repeat conflict error on hc2, got %v", hc2.win.errLedger.entries)
	}

	// Hiding window 1 must NOT disturb active resolution or seq ordering.
	hc1.win.hide()
	if hc1.win.mountedActions["doc.shared"].seq != seq1 || app.lookupAction("doc.shared") != a1.meta {
		t.Fatal("hide() must not alter mountedActions seq or active entry")
	}
	hc1.win.show()

	// Closing windows in order promotes queued candidates strictly by ascending seq: A1 -> A2 -> A3 -> nil.
	hc1.Close()
	if app.lookupAction("doc.shared") != a2.meta {
		t.Fatalf("after closing w1 expected promotion to a2, got %v", app.lookupAction("doc.shared"))
	}
	hc2.Close()
	if app.lookupAction("doc.shared") != a3.meta {
		t.Fatalf("after closing w2 expected promotion to a3, got %v", app.lookupAction("doc.shared"))
	}
	hc3.Close()
	if app.lookupAction("doc.shared") != nil {
		t.Fatal("doc.shared should be cleared after all three windows close")
	}

	// removeWindowActions on already-dead App must not revive app.actions.
	hc4 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().Action(a1).Style(NewStyle().Width(40).Height(40).Build())})
	app.closeApp()
	if app.actions != nil || app.lookupAction("doc.shared") != nil {
		t.Fatal("closeApp must clear app.actions and lookupAction must return nil")
	}
	hc4.Close()
	if app.actions != nil {
		t.Fatal("removeWindowActions on dead App must not revive app.actions")
	}
}

func TestErrorBoundaryReplacesActionsAndOnErrorCloseReentry(t *testing.T) {
	t.Parallel()

	oldAct := NewAction("eb.old", Read)
	fbAct := NewAction("eb.fallback", Interact)
	shouldPanic := NewState(false)
	root := ErrorBoundary(
		func(cx *Cx) Element {
			if shouldPanic.Get(cx) {
				panic(errors.New("boundary boom"))
			}
			return Div().Action(oldAct).Style(NewStyle().Width(60).Height(40).Build())
		},
		func(error, func()) Element {
			return Div().Action(fbAct).Style(NewStyle().Width(60).Height(40).Build())
		},
	)
	app := NewApp()
	defer app.closeApp()
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root})
	defer hc.Close()
	if app.lookupAction("eb.old") != oldAct.meta || app.lookupAction("eb.fallback") != nil {
		t.Fatalf("before panic: old=%v fb=%v", app.lookupAction("eb.old"), app.lookupAction("eb.fallback"))
	}
	shouldPanic.Set(true)
	hc.Frame()
	if app.lookupAction("eb.old") != nil || app.lookupAction("eb.fallback") != fbAct.meta {
		t.Fatalf("after panic: old=%v fb=%v", app.lookupAction("eb.old"), app.lookupAction("eb.fallback"))
	}

	// Case A: closing only the window (keeping App alive) inside OnError during a real Frame()
	// cleans safeAct from both mountedActions and active while leaving App alive.
	safeAct := NewAction("safe.act", Read)
	x1, x2 := NewAction("re.x", Read), NewAction("re.x", Mutate)
	z1, z2 := NewAction("re.z", Read), NewAction("re.z", Mutate)
	appWinOnly := NewApp()
	defer appWinOnly.closeApp()
	appWinOnly.RegisterActions(z1)
	showWinOnlyConflict := NewState(false)
	var hcWinOnly *headlessCore
	winOnlyCalls := 0
	appWinOnly.OnError(func(error) {
		winOnlyCalls++
		if hcWinOnly != nil {
			hcWinOnly.Close()
		}
	})
	hcWinOnly = newHeadlessCore(corebridge.HeadlessConfig{
		App: appWinOnly,
		Root: Func(func(cx *Cx) Element {
			if !showWinOnlyConflict.Get(cx) {
				return Div().Style(NewStyle().Width(60).Height(40).Build())
			}
			return Div(
				Div().Action(safeAct),
				Div().Action(x1), Div().Action(x2),
				Div().Action(z2),
			).Style(NewStyle().Width(60).Height(40).Build())
		}),
	})
	showWinOnlyConflict.Set(true)
	hcWinOnly.Frame()
	if !hcWinOnly.isClosed() || !appWinOnly.isAlive() || winOnlyCalls == 0 {
		t.Fatalf("win-only Close reentry: closed=%v alive=%v calls=%d", hcWinOnly.isClosed(), appWinOnly.isAlive(), winOnlyCalls)
	}
	if hcWinOnly.win.mountedActions != nil || appWinOnly.lookupAction("safe.act") != nil {
		t.Fatalf("win-only Close must remove safe.act: mounted=%v active=%v", hcWinOnly.win.mountedActions, appWinOnly.lookupAction("safe.act"))
	}

	// Case B: closing both window and App inside OnError during a real Frame()
	// stops remaining reports and leaves app.actions nil.
	app2 := NewApp()
	app2.RegisterActions(z1)
	y1, y2 := NewAction("re.y", Read), NewAction("re.y", Mutate)
	showConflict := NewState(false)
	var hcClose *headlessCore
	onErrCalls := 0
	app2.OnError(func(error) {
		onErrCalls++
		if hcClose != nil {
			hcClose.Close()
		}
		app2.closeApp()
	})
	conflictRoot := Func(func(cx *Cx) Element {
		if !showConflict.Get(cx) {
			return Div().Style(NewStyle().Width(60).Height(40).Build())
		}
		return Div(
			Div().Action(safeAct),
			Div().Action(x1), Div().Action(x2),
			Div().Action(y1), Div().Action(y2),
			Div().Action(z2),
		).Style(NewStyle().Width(60).Height(40).Build())
	})
	hcClose = newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: conflictRoot})
	showConflict.Set(true)
	hcClose.Frame()
	if !hcClose.isClosed() || onErrCalls != 1 || app2.actions != nil || app2.lookupAction("safe.act") != nil {
		t.Fatalf("reentrant closeApp in Frame OnError: closed=%v calls=%d actions=%v", hcClose.isClosed(), onErrCalls, app2.actions)
	}
}

func TestSyncNodeInteractClearsLastAction(t *testing.T) {
	t.Parallel()
	act := NewAction("solo.act", Read)
	hasAct := NewState(true)
	root := Func(func(cx *Cx) Element {
		if hasAct.Get(cx) {
			return Div().Action(act).Style(NewStyle().Width(40).Height(40).Build())
		}
		return Div().Style(NewStyle().Width(40).Height(40).Build())
	})
	app := NewApp()
	defer app.closeApp()
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: root})
	defer hc.Close()
	if app.lookupAction("solo.act") != act.meta {
		t.Fatal("expected solo.act mounted")
	}
	hasAct.Set(false)
	hc.Frame()
	if app.lookupAction("solo.act") != nil {
		t.Fatal("clearing last action (c.interact = nil) must clear active")
	}

	// Host flagHidden flip through Component / Func wrapper.
	hostHidden := NewState(false)
	hostRoot := Func(func(cx *Cx) Element {
		child := Div().Action(act).Style(NewStyle().Width(40).Height(40).Build())
		if hostHidden.Get(cx) {
			return Div(Func(func(*Cx) Element { return child })).Style(NewStyle().Hidden(true).Build())
		}
		return Div(Func(func(*Cx) Element { return child }))
	})
	appHost := NewApp()
	defer appHost.closeApp()
	hcHost := newHeadlessCore(corebridge.HeadlessConfig{App: appHost, Root: hostRoot})
	defer hcHost.Close()
	if appHost.lookupAction("solo.act") != act.meta {
		t.Fatal("expected host visible solo.act mounted")
	}
	hostHidden.Set(true)
	hcHost.Frame()
	if appHost.lookupAction("solo.act") != nil {
		t.Fatal("expected host hidden solo.act masked")
	}
}

func TestDivDeclareActionCatalogAndIsolation(t *testing.T) {
	t.Parallel()

	// 1. actionDescriptorMeta 4 branches: nil, typed-nil (*Action / *ActionOf), unnamed, valid.
	var nilAct *Action
	var nilActOf *ActionOf[int]
	unnamed := NewAction("", Read)
	actA := NewAction("catalog.alpha", Read)
	actB := NewActionOf[int]("catalog.beta", Mutate)
	if actionDescriptorMeta(nil) != nil ||
		actionDescriptorMeta(nilAct) != nil ||
		actionDescriptorMeta(nilActOf) != nil ||
		actionDescriptorMeta(unnamed) != nil ||
		actionDescriptorMeta(actA) != actA.meta ||
		actionDescriptorMeta(actB) != actB.meta {
		t.Fatal("actionDescriptorMeta 4-branch contract mismatch")
	}

	// 2. Build-time divInteract.declaredAction overwrite A->B and nil clear (plus nil receiver safety).
	var nilDiv *DivElement
	if nilDiv.DeclareAction(actA) != nil {
		t.Fatal("nil DivElement.DeclareAction must return nil")
	}
	d := Div().DeclareAction(actA)
	if d.interact == nil || d.interact.declaredAction != actA.meta {
		t.Fatal("DeclareAction(actA) did not set divInteract.declaredAction")
	}
	d.DeclareAction(actB)
	if d.interact.declaredAction != actB.meta {
		t.Fatal("DeclareAction(actB) did not overwrite divInteract.declaredAction")
	}
	d.DeclareAction(nil)
	if d.interact != nil {
		t.Fatal("DeclareAction(nil) must prune empty divInteract")
	}

	// 3. Catalog registration, hide removal, and 5-way isolation (click, key L2, modal, :active, semantic activate).
	app := NewApp()
	showHost := NewState(true)
	useB := NewState(false)
	clearDecl := NewState(false)
	showModal := NewState(false)
	hostRef := NewRef()
	cardClicks := 0
	keyBubbleHits := 0
	bgActionHits := 0

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                200,
		Height:               140,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			var desc ActionDescriptor = actA
			if useB.Get(cx) {
				desc = actB
			}
			if clearDecl.Get(cx) {
				desc = nil
			}
			var modalContent func(*Cx) Element
			if showModal.Get(cx) {
				modalContent = func(*Cx) Element {
					return Div().ID("modal-box").Focusable(true).Style(NewStyle().Width(60).Height(40).Build())
				}
			}
			return Column(
				Div(
					Div().ID("decl-div").Ref(hostRef).Focusable(true).
						DeclareAction(actA).DeclareAction(desc).
						Style(NewStyle().Width(80).Height(40).Hidden(!showHost.Get(cx)).Build()),
				).Style(NewStyle().Width(120).Height(80).Build()).
					OnClick(func(*Cx) { cardClicks++ }).
					OnKeyDown(func(_ *Cx, ev KeyEvent) bool {
						if ev.Key == KeyEnter {
							keyBubbleHits++
							return true
						}
						return false
					}),
				Overlay(OverlaySpec{
					Modal:   true,
					Content: modalContent,
				}),
			)
		}),
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	hostNode := tree.arena.resolve(hostRef.NodeID())
	if hostNode == nil || hostNode.cold == nil || hostNode.cold.interact == nil || hostNode.cold.interact.declaredAction != actA.meta {
		t.Fatalf("reconciled interactCold.declaredAction mismatch: %+v", hostNode)
	}
	if app.lookupAction("catalog.alpha") != actA.meta {
		t.Fatal("DeclareAction did not register actA in App action catalog")
	}

	// 5-way isolation checks:
	// (a) Pointer click passes through decl-div to parent card (not a click target) and sets no :active.
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 20, Y: 20}})
	hc.Frame()
	if hostNode.flags&flagHasActive != 0 {
		t.Fatal("DeclareAction-only Div must not become :active target")
	}
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	hc.Frame()
	if cardClicks != 1 {
		t.Fatalf("DeclareAction-only Div intercepted click from parent card: cardClicks=%d", cardClicks)
	}
	// (b) Keyboard L2 does NOT treat decl-div as keyActivatable -> Enter bubbles to parent OnKeyDown.
	hc.win.requestFocusRef(hostRef)
	hc.Settle()
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	hc.Frame()
	if keyBubbleHits != 1 {
		t.Fatalf("DeclareAction-only Div swallowed Enter in L2: keyBubbleHits=%d", keyBubbleHits)
	}
	// (c) Semantic capabilities: no semActActivate.
	if semanticNodeSupportsAction(tree, hostNode, semActActivate) {
		t.Fatal("DeclareAction-only Div must not expose semActActivate")
	}

	// Update A -> B, hide removes from catalog, show restores, clear removes.
	useB.Set(true)
	hc.Frame()
	if app.lookupAction("catalog.alpha") != nil || app.lookupAction("catalog.beta") != actB.meta {
		t.Fatalf("DeclareAction A->B catalog update failed: a=%v b=%v", app.lookupAction("catalog.alpha"), app.lookupAction("catalog.beta"))
	}
	showHost.Set(false)
	hc.Frame()
	if app.lookupAction("catalog.beta") != nil {
		t.Fatal("hiding DeclareAction Div must remove action from catalog")
	}
	showHost.Set(true)
	hc.Frame()
	if app.lookupAction("catalog.beta") != actB.meta {
		t.Fatal("re-showing DeclareAction Div must restore action in catalog")
	}
	clearDecl.Set(true)
	hc.Frame()
	if app.lookupAction("catalog.beta") != nil {
		t.Fatal("clearing DeclareAction(nil) must remove action from catalog")
	}

	// (d) Modal isolation: restore DeclareAction(actA) on background Div, register app handler,
	// and open Modal overlay -> background DeclareAction-only Div neither bypasses modal blocking
	// on pointer/key input nor unlocks modal-blocked indirect dispatch.
	useB.Set(false)
	clearDecl.Set(false)
	app.On(actA.Handle(func(*Cx) error {
		bgActionHits++
		return nil
	}))
	showModal.Set(true)
	hc.Frame()
	hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary, Position: Point{X: 20, Y: 20}})
	hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, Primary: true, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	hc.win.sendKey(KeyEvent{Key: KeyEnter})
	hc.Frame()
	if cardClicks != 1 || keyBubbleHits != 1 {
		t.Fatalf("DeclareAction-only background Div bypassed modal overlay: clicks=%d keys=%d", cardClicks, keyBubbleHits)
	}
	if handled, err := hc.win.dispatchIndirectInScope(hostRef.NodeID(), actA, activeModalNode(tree)); handled || !errors.Is(err, errModalBlockedAction) || bgActionHits != 0 {
		t.Fatalf("DeclareAction-only background Div unlocked modal-blocked dispatch: handled=%v err=%v hits=%d", handled, err, bgActionHits)
	}
	showModal.Set(false)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after DeclareAction transitions failed: %v", err)
	}

	// 4. White-box compareDeclaredAction / compareNodeInteract all branches.
	nA := &RenderNode{cold: &nodeCold{interact: &interactCold{declaredAction: actA.meta}}}
	nB := &RenderNode{cold: &nodeCold{interact: &interactCold{declaredAction: actB.meta}}}
	nNil := &RenderNode{cold: &nodeCold{interact: &interactCold{}}}
	if err := compareNodeInteract("/eq", nA, nA); err != nil {
		t.Fatalf("compareNodeInteract equal declaredAction failed: %v", err)
	}
	if err := compareNodeInteract("/nil", nNil, nNil); err != nil {
		t.Fatalf("compareNodeInteract nil declaredAction failed: %v", err)
	}
	if err := compareNodeInteract("/pres", nA, nNil); err == nil {
		t.Fatal("expected declaredAction presence mismatch")
	}
	if err := compareNodeInteract("/diff", nA, nB); err == nil {
		t.Fatal("expected declaredAction meta mismatch")
	}
}
