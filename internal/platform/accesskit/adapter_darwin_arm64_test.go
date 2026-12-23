//go:build darwin && !ios && arm64

package accesskit

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func newStubMacOSLibrary(onUpdate, onFocus func(), onFree func(uintptr)) (*Library, *int, *int, *int) {
	var lib Library
	stubCommonProcedures(&lib.common)
	var childrenCalls, focusCalls, hitTestCalls int
	var nextHandle uintptr = 100
	activatedTokens := make(map[uintptr]bool)
	activateQuery := func(token uintptr) {
		if activatedTokens[token] {
			return
		}
		activatedTokens[token] = true
		_ = activateUpdate(&lib, token)
	}
	lib.platform.newAdapter = func(_ uintptr, _ bool, _, _ uintptr) uintptr {
		nextHandle++
		return nextHandle
	}
	lib.platform.freeAdapter = func(handle uintptr) {
		if onFree != nil {
			onFree(handle)
		}
	}
	lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
		if activatedTokens[token] {
			_ = buildUpdate(&lib, token)
		}
		if onUpdate != nil {
			onUpdate()
		}
		return 0
	}
	lib.platform.updateFocus = func(_ uintptr, _ bool) uintptr {
		if onFocus != nil {
			onFocus()
		}
		return 0
	}
	lib.platform.viewChildren = func(_, _, token uintptr) uintptr {
		childrenCalls++
		activateQuery(token)
		return 0x101
	}
	lib.platform.focus = func(_, _, token uintptr) uintptr {
		focusCalls++
		activateQuery(token)
		return 0x102
	}
	lib.platform.hitTest = func(_ uintptr, _, _ float64, _, token uintptr) uintptr {
		hitTestCalls++
		activateQuery(token)
		return 0x103
	}
	lib.platform.raiseEvents = func(uintptr) {}
	return &lib, &childrenCalls, &focusCalls, &hitTestCalls
}

func TestMacOSAdapterOnDemandLifecycle(t *testing.T) {
	var events []string
	var freed []uintptr
	lib, childrenCalls, focusCalls, hitTestCalls := newStubMacOSLibrary(
		func() { events = append(events, "updateIfActive") },
		func() { events = append(events, "updateFocus") },
		func(h uintptr) { freed = append(freed, h) },
	)

	var activateCalls int
	var a *Adapter
	a = lib.NewAdapter(0xfeed, false, 1, &platformHandlerStub{}, func(func()) {}, func() {
		activateCalls++
		events = append(events, "onActivate")
	})

	if a.Publishes() || a.HasRoot() {
		t.Fatalf("new adapter Publishes=%v HasRoot=%v, want false/false", a.Publishes(), a.HasRoot())
	}

	root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
	a.SetRoot(root)
	a.SetScale(2)
	a.SetFocused(true)
	a.Update()

	if a.Publishes() || !a.HasRoot() || !a.dirty || !a.focusDirty {
		t.Fatalf("inactive Update altered readiness: publishes=%v hasRoot=%v dirty=%v focusDirty=%v",
			a.Publishes(), a.HasRoot(), a.dirty, a.focusDirty)
	}
	if activateCalls != 0 || len(events) != 0 {
		t.Fatalf("inactive Update called callbacks: activate=%d events=%v", activateCalls, events)
	}

	if got := a.Children(); got != 0x101 {
		t.Fatalf("Children() = %#x, want 0x101", got)
	}
	if !a.Publishes() || activateCalls != 1 || *childrenCalls != 1 {
		t.Fatalf("first Children(): publishes=%v activate=%d childrenCalls=%d", a.Publishes(), activateCalls, *childrenCalls)
	}
	if len(events) != 2 || events[0] != "onActivate" || events[1] != "updateFocus" {
		t.Fatalf("activation order = %v, want [onActivate updateFocus]", events)
	}

	// Subsequent queries must not reactivate.
	if got := a.Focus(); got != 0x102 {
		t.Fatalf("Focus() = %#x, want 0x102", got)
	}
	if got := a.HitTest(10, 20); got != 0x103 {
		t.Fatalf("HitTest() = %#x, want 0x103", got)
	}
	if activateCalls != 1 || *focusCalls != 1 || *hitTestCalls != 1 {
		t.Fatalf("queries re-activated: activate=%d focusCalls=%d hitTestCalls=%d",
			activateCalls, *focusCalls, *hitTestCalls)
	}

	// Active Update now pushes staged updates through updateIfActive.
	events = nil
	a.SetScale(1)
	a.Update()
	if len(events) != 1 || events[0] != "updateIfActive" {
		t.Fatalf("active Update events = %v, want [updateIfActive]", events)
	}

	token := a.token
	handle := a.handle
	a.Close()
	if a.Publishes() || a.HasRoot() || len(freed) != 1 || freed[0] != handle {
		t.Fatalf("Close state mismatch: publishes=%v hasRoot=%v freed=%v", a.Publishes(), a.HasRoot(), freed)
	}

	// Operations after Close must be safe no-ops.
	a.Update()
	a.SyncFocus()
	if a.Children() != 0 || a.Focus() != 0 || a.HitTest(1, 2) != 0 || activateUpdate(lib, token) != 0 {
		t.Fatal("closed adapter processed query or callback")
	}
}

func TestMacOSAdapterQueryEntryPoints(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query func(*Adapter) uintptr
		want  uintptr
	}{
		{name: "Focus", query: func(a *Adapter) uintptr { return a.Focus() }, want: 0x102},
		{name: "HitTest", query: func(a *Adapter) uintptr { return a.HitTest(5, 6) }, want: 0x103},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var onFocusCalled bool
			lib, _, _, _ := newStubMacOSLibrary(nil, func() { onFocusCalled = true }, nil)
			var activateCalls int
			var a *Adapter
			a = lib.NewAdapter(0xface, false, 1, &platformHandlerStub{}, func(func()) {}, func() {
				activateCalls++
				if !a.Publishes() {
					t.Error("Publishes() must already be true inside onActivate")
				}
			})
			defer a.Close()
			a.SetFocused(true)
			if got := tc.query(a); got != tc.want {
				t.Fatalf("query = %#x, want %#x", got, tc.want)
			}
			if !a.Publishes() || activateCalls != 1 || !onFocusCalled {
				t.Fatalf("publishes=%v activateCalls=%d onFocusCalled=%v", a.Publishes(), activateCalls, onFocusCalled)
			}
		})
	}
}

func TestMacOSAdapterActivateCallbackAndReentrantClose(t *testing.T) {
	libStub, childrenCalls, _, _ := newStubMacOSLibrary(nil, nil, nil)

	// Reentrant Close inside onActivate must abort query safely.
	var reentrant *Adapter
	reentrant = libStub.NewAdapter(0xbeef, false, 1, &platformHandlerStub{}, func(func()) {}, func() {
		reentrant.Close()
	})
	if got := reentrant.Children(); got != 0 || *childrenCalls != 0 || reentrant.Publishes() {
		t.Fatalf("reentrant close did not abort: got=%#x childrenCalls=%d publishes=%v",
			got, *childrenCalls, reentrant.Publishes())
	}

	// Empty staged root returns 0 (Placeholder) without panicking.
	placeholder := libStub.NewAdapter(0xcafe, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
	defer placeholder.Close()
	if got := activateUpdate(libStub, placeholder.token); got != 0 || !placeholder.Publishes() {
		t.Fatalf("placeholder activateUpdate = %#x, publishes=%v, want 0/true", got, placeholder.Publishes())
	}

	// Real library activation builds and clears dirty when onActivate stages a root.
	lib := requireTestLibrary(t)
	var updateFree func(uintptr)
	if err := bindSymbol(lib.handle, symbolBinding{"accesskit_tree_update_free", &updateFree}); err != nil {
		t.Fatalf("bind accesskit_tree_update_free: %v", err)
	}
	wrapped := wrapTestLibrary(lib.common, &libStub.platform)
	var built *Adapter
	built = wrapped.NewAdapter(0, false, 1, &platformHandlerStub{}, func(func()) {}, func() {
		built.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Lazy", Checked: -1})
	})
	defer built.Close()

	treeUpdate := activateUpdate(wrapped, built.token)
	if treeUpdate == 0 {
		t.Fatal("activateUpdate returned null even though onActivate staged a root")
	}
	updateFree(treeUpdate)
	if built.dirty || !built.Publishes() {
		t.Fatalf("after activateUpdate: dirty=%v publishes=%v, want false/true", built.dirty, built.Publishes())
	}
}

type platformHandlerStub struct {
	platform.Handler
}

func wrapTestLibrary(common procedures, src *platformProcedures) *Library {
	return &Library{
		common: common,
		platform: platformProcedures{
			newAdapter:     src.newAdapter,
			freeAdapter:    src.freeAdapter,
			updateIfActive: src.updateIfActive,
			updateFocus:    src.updateFocus,
			viewChildren:   src.viewChildren,
			focus:          src.focus,
			hitTest:        src.hitTest,
			raiseEvents:    src.raiseEvents,
		},
	}
}

func TestMacOSAdapterTextLinesCloseAbortsBeforeNative(t *testing.T) {
	var freed []uintptr
	var raised []uintptr
	var updateCalls, updateNewCalls int
	var a *Adapter

	lib, _, _, _ := newStubMacOSLibrary(nil, nil, func(h uintptr) { freed = append(freed, h) })
	stubCommonProcedures(&lib.common)
	lib.common.updateNew = func(uintptr, uint64) uintptr {
		updateNewCalls++
		return 0x7001
	}
	lib.platform.updateIfActive = func(_, _, _ uintptr) uintptr {
		updateCalls++
		return 0x9999
	}
	lib.platform.raiseEvents = func(ev uintptr) { raised = append(raised, ev) }

	h := &textLinesTestHandler{
		text: platform.AccessibleText{
			ID:   "notes",
			Text: "abc",
			Lines: []platform.TextLine{
				{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
			},
		},
	}
	h.onTextLines = func(string) {
		a.Close()
	}

	a = lib.NewAdapter(0xf1, true, 1, h, func(func()) {}, nil)
	origHandle := a.handle
	if a.Children() != 0x101 || !a.Publishes() {
		t.Fatal("failed to activate macOS adapter")
	}

	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
		},
	}
	a.SetRoot(root)
	a.Update()

	if updateCalls != 0 || updateNewCalls != 0 {
		t.Fatalf("entered native update after Close inside TextLines: update=%d updateNew=%d", updateCalls, updateNewCalls)
	}
	if len(freed) != 1 || freed[0] != origHandle {
		t.Fatalf("freeAdapter = %v, want [%#x]", freed, origHandle)
	}
	if len(raised) != 0 {
		t.Fatalf("raised events = %v, want none", raised)
	}
	if a.Invalidate() || a.Children() != 0 || a.Focus() != 0 || a.HitTest(1, 2) != 0 {
		t.Fatal("closed adapter retained stale state or processed query")
	}
	a.Close()
	if len(freed) != 1 {
		t.Fatalf("duplicate Close freed twice: freed=%v", freed)
	}
}

func TestMacOSAdapterCloseDuringNativeDefersFree(t *testing.T) {
	t.Run("updateIfActive-close", func(t *testing.T) {
		var freed []uintptr
		var raised []uintptr
		var freedMidNative int
		var factoryResult uintptr
		var freeReqCalls int
		var lookupDuringRaise *Adapter
		var a *Adapter

		lib, _, _, _ := newStubMacOSLibrary(nil, nil, func(h uintptr) { freed = append(freed, h) })
		stubCommonProcedures(&lib.common)
		lib.common.actionRequestFree = func(*nativeActionRequest) { freeReqCalls++ }
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			factoryResult = buildUpdate(lib, token)
			a.Close()
			a.Close()
			freedMidNative = len(freed)
			return 0x9999
		}
		lib.platform.raiseEvents = func(ev uintptr) {
			raised = append(raised, ev)
			lookupDuringRaise = adapters.byToken[a.token]
			handleAction(lib, &nativeActionRequest{}, a.token)
		}

		a = lib.NewAdapter(0xf2, true, 1, &platformHandlerStub{}, func(func()) {}, nil)
		origHandle := a.handle
		tok := a.token
		if a.Children() != 0x101 || !a.Publishes() {
			t.Fatal("failed to activate adapter")
		}
		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Checked: -1})
		a.Update()

		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called inside updateIfActive: freedMidNative=%d", freedMidNative)
		}
		if factoryResult == 0 {
			t.Fatal("buildUpdate returned 0 for pre-staged update during reentrant Close")
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
		}
		if len(raised) != 1 || raised[0] != 0x9999 {
			t.Fatalf("raised = %#x, want [0x9999]", raised)
		}
		if lookupDuringRaise != a || freeReqCalls != 1 {
			t.Fatalf("byToken dropped before raiseEvents finished: lookup=%v freeReq=%d", lookupDuringRaise, freeReqCalls)
		}
		if _, exists := adapters.byToken[tok]; exists {
			t.Fatalf("token %d still present in adapters.byToken after raiseEvents completed", tok)
		}
	})

	t.Run("updateFocus-close", func(t *testing.T) {
		var freed []uintptr
		var raised []uintptr
		var freedMidNative int
		var a *Adapter

		lib, _, _, _ := newStubMacOSLibrary(nil, nil, func(h uintptr) { freed = append(freed, h) })
		stubCommonProcedures(&lib.common)
		lib.platform.updateFocus = func(_ uintptr, _ bool) uintptr {
			a.Close()
			freedMidNative = len(freed)
			return 0x8888
		}
		lib.platform.raiseEvents = func(ev uintptr) { raised = append(raised, ev) }

		a = lib.NewAdapter(0xf3, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
		origHandle := a.handle
		if a.Children() != 0x101 {
			t.Fatal("failed to activate adapter")
		}
		a.SetFocused(true)
		a.SyncFocus()

		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called inside updateFocus: freedMidNative=%d", freedMidNative)
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
		}
		if len(raised) != 1 || raised[0] != 0x8888 {
			t.Fatalf("raised = %#x, want [0x8888]", raised)
		}
	})

	for _, tc := range []struct {
		name  string
		setup func(*Library, *Adapter, *int, *[]uintptr)
		query func(*Adapter) uintptr
	}{
		{
			name: "viewChildren-close",
			setup: func(lib *Library, a *Adapter, freedMid *int, freed *[]uintptr) {
				lib.platform.viewChildren = func(_, _, _ uintptr) uintptr {
					a.Close()
					*freedMid = len(*freed)
					return 0x101
				}
			},
			query: func(a *Adapter) uintptr { return a.Children() },
		},
		{
			name: "focus-close",
			setup: func(lib *Library, a *Adapter, freedMid *int, freed *[]uintptr) {
				lib.platform.focus = func(_, _, _ uintptr) uintptr {
					a.Close()
					*freedMid = len(*freed)
					return 0x102
				}
			},
			query: func(a *Adapter) uintptr { return a.Focus() },
		},
		{
			name: "hitTest-close",
			setup: func(lib *Library, a *Adapter, freedMid *int, freed *[]uintptr) {
				lib.platform.hitTest = func(_ uintptr, _, _ float64, _, _ uintptr) uintptr {
					a.Close()
					*freedMid = len(*freed)
					return 0x103
				}
			},
			query: func(a *Adapter) uintptr { return a.HitTest(10, 20) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var freed []uintptr
			var freedMid int
			lib, _, _, _ := newStubMacOSLibrary(nil, nil, func(h uintptr) { freed = append(freed, h) })
			a := lib.NewAdapter(0xf4, true, 1, &platformHandlerStub{}, func(func()) {}, nil)
			origHandle := a.handle
			tok := a.token
			tc.setup(lib, a, &freedMid, &freed)

			if got := tc.query(a); got != 0 {
				t.Fatalf("query returned %#x after reentrant Close, want 0", got)
			}
			if freedMid != 0 {
				t.Fatalf("freeAdapter ran while native query was still active: freedMid=%d", freedMid)
			}
			if len(freed) != 1 || freed[0] != origHandle {
				t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
			}
			if _, exists := adapters.byToken[tok]; exists {
				t.Fatalf("token %d remained in adapters.byToken after unwind", tok)
			}
		})
	}
}

func TestMacOSAdapterBuildUpdateNeverNullAndPlaceholderPromotesFirstTree(t *testing.T) {
	t.Run("closed-buildUpdate-returns-owned-minimal-update", func(t *testing.T) {
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		stubCommonProcedures(&lib.common)
		var updateNewCalls, treeNewCalls int
		lib.common.updateNew = func(uintptr, uint64) uintptr {
			updateNewCalls++
			return 0x7001
		}
		lib.common.treeNew = func(uint64) uintptr {
			treeNewCalls++
			return 0x7002
		}

		// When the native AccessKit dylib is present, verify the minimal update is real and freeable.
		if realLib, err := Load(); err == nil {
			wrapped := wrapTestLibrary(realLib.common, &lib.platform)
			a := wrapped.NewAdapter(0xaa, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
			tok := a.token
			a.Close()
			got := buildUpdate(wrapped, tok)
			if got == 0 {
				t.Fatal("buildUpdate(closed token) returned 0 with real library")
			}
			var updateFree func(uintptr)
			if err := bindSymbol(realLib.handle, symbolBinding{"accesskit_tree_update_free", &updateFree}); err != nil {
				t.Fatalf("bind accesskit_tree_update_free: %v", err)
			}
			updateFree(got)
			return
		}

		a := lib.NewAdapter(0xab, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
		tok := a.token
		a.Close()
		if got := buildUpdate(lib, tok); got == 0 || updateNewCalls != 1 || treeNewCalls != 1 {
			t.Fatalf("buildUpdate(closed token) = %#x updateNew=%d treeNew=%d, want non-zero owned update",
				got, updateNewCalls, treeNewCalls)
		}
	})

	t.Run("placeholder-first-Update-promotes-active-without-second-query", func(t *testing.T) {
		var activateCalls, builtCount int
		var builtToken uintptr
		lib, childrenCalls, focusCalls, hitTestCalls := newStubMacOSLibrary(nil, nil, nil)
		origViewChildren := lib.platform.viewChildren
		lib.platform.viewChildren = func(h, cb, token uintptr) uintptr {
			activateCalls++
			return origViewChildren(h, cb, token)
		}
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			if got := buildUpdate(lib, token); got == 0 {
				t.Error("buildUpdate returned 0")
			}
			builtCount++
			builtToken = token
			return 0
		}

		a := lib.NewAdapter(0xac, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
		defer a.Close()

		// Inactive Update retains dirty and publishedScale=0 before the first query.
		a.SetScale(2)
		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "PreQuery", Checked: -1})
		a.Update()
		if !a.dirty || a.publishedScale != 0 || builtCount != 0 || a.nativeReady {
			t.Fatalf("inactive Update mutated state: dirty=%v scale=%v built=%d nativeReady=%v",
				a.dirty, a.publishedScale, builtCount, a.nativeReady)
		}

		// Staging nil before activation transitions to Placeholder on first query while keeping dirty staged.
		a.SetRoot(nil)
		if got := a.Children(); got != 0x101 {
			t.Fatalf("Children = %#x, want 0x101", got)
		}
		if !a.Publishes() || !a.nativeReady || !a.dirty || !a.Pending() {
			t.Fatalf("unexpected Placeholder state: publishes=%v nativeReady=%v dirty=%v pending=%v",
				a.Publishes(), a.nativeReady, a.dirty, a.Pending())
		}

		// Clear dirty root via nil-root query path vs fresh Placeholder adapter:
		// verify clean Placeholder (root=nil at Children) -> SetRoot + Update promotes directly.
		b := lib.NewAdapter(0xad, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
		defer b.Close()
		if got := b.Children(); got != 0x101 {
			t.Fatalf("Placeholder Children = %#x, want 0x101", got)
		}
		if !b.nativeReady || b.Pending() || builtCount != 0 {
			t.Fatalf("empty Placeholder should not be Pending: nativeReady=%v pending=%v built=%d",
				b.nativeReady, b.Pending(), builtCount)
		}

		b.SetScale(2)
		b.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "First", Checked: -1})
		if !b.Pending() {
			t.Fatal("Pending() = false after staging first root in Placeholder")
		}
		b.Update()

		if builtCount != 1 || builtToken != b.token || b.stagedUpdate != nil || b.dirty || b.Pending() || b.publishedScale != 2 {
			t.Fatalf("Placeholder Update promotion failed: built=%d tok=%d/%d staged=%v dirty=%v pending=%v scale=%v",
				builtCount, builtToken, b.token, b.stagedUpdate != nil, b.dirty, b.Pending(), b.publishedScale)
		}
		if *childrenCalls != 2 || *focusCalls != 0 || *hitTestCalls != 0 || activateCalls != 2 {
			t.Fatalf("unexpected extra queries: children=%d focus=%d hitTest=%d activateCalls=%d",
				*childrenCalls, *focusCalls, *hitTestCalls, activateCalls)
		}
	})
}

func TestMacOSAdapterPrepareQueryIsolatesOnActivateFromNestedQueriesAndMapperUpdates(t *testing.T) {
	lib, childrenCalls, focusCalls, hitTestCalls := newStubMacOSLibrary(nil, nil, nil)
	stubCommonProcedures(&lib.common)

	var a *Adapter
	var nestedChildren, nestedFocus, nestedHitTest uintptr
	var updateCallsDuringActivate int
	lib.platform.updateIfActive = func(_, _, _ uintptr) uintptr {
		updateCallsDuringActivate++
		return 0
	}
	lib.platform.viewChildren = func(_, _, token uintptr) uintptr {
		*childrenCalls++
		if u := activateUpdate(lib, token); u == 0 {
			t.Error("activateUpdate returned 0 despite staged root inside onActivate")
		}
		return 0x501
	}

	a = lib.NewAdapter(0xad, false, 1, &platformHandlerStub{}, func(func()) {}, func() {
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{{ID: "btn", Role: "button", Label: "OK", Checked: -1}},
		})
		a.SetScale(2)
		a.SetFocused(true)
		// Nested queries and incremental mapper Update()/SyncFocus() during onActivate must be blocked.
		nestedChildren = a.Children()
		nestedFocus = a.Focus()
		nestedHitTest = a.HitTest(1, 2)
		a.Update()
	})
	defer a.Close()

	if got := a.Children(); got != 0x501 {
		t.Fatalf("outer Children = %#x, want 0x501", got)
	}
	if nestedChildren != 0 || nestedFocus != 0 || nestedHitTest != 0 {
		t.Fatalf("nested queries ran during onActivate: children=%#x focus=%#x hitTest=%#x",
			nestedChildren, nestedFocus, nestedHitTest)
	}
	if *childrenCalls != 1 || *focusCalls != 0 || *hitTestCalls != 0 {
		t.Fatalf("native query counts = (%d,%d,%d), want (1,0,0)", *childrenCalls, *focusCalls, *hitTestCalls)
	}
	if updateCallsDuringActivate != 0 {
		t.Fatalf("Update() bypassed query isolation and called updateIfActive %d times", updateCallsDuringActivate)
	}
	if a.publishedScale != 2 || a.mapper.byKey[nodeKey{id: "btn"}] == nil {
		t.Fatalf("activateUpdate did not publish staged root/scale after isolated onActivate: scale=%v btn=%v",
			a.publishedScale, a.mapper.byKey[nodeKey{id: "btn"}])
	}
}

func TestMacOSAdapterNewAdapterZeroDropsToken(t *testing.T) {
	lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
	lib.platform.newAdapter = func(_ uintptr, _ bool, _, _ uintptr) uintptr { return 0 }

	before := len(adapters.byToken)
	a := lib.NewAdapter(0xfe, true, 1, &platformHandlerStub{}, func(func()) {}, nil)
	if a == nil {
		t.Fatal("NewAdapter returned nil, want inert non-nil adapter")
	}
	if a.handle != 0 || a.token != 0 || len(adapters.byToken) != before {
		t.Fatalf("newAdapter==0 kept state: handle=%#x token=%d len=%d want=%d",
			a.handle, a.token, len(adapters.byToken), before)
	}
	if a.Publishes() || a.Children() != 0 || a.Focus() != 0 || a.HitTest(1, 2) != 0 {
		t.Fatal("inert adapter unexpectedly active")
	}
	a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Checked: -1})
	a.Update()
	a.Close()
}

func TestMacOSAdapterPlaceholderAndReentrancy(t *testing.T) {
	t.Run("placeholder-first-Update-promotes-active-and-publishes-delta", func(t *testing.T) {
		var pushed [][]uint64
		var current []uint64
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		lib.common.updatePush = func(_ uintptr, id uint64, _ uintptr) {
			current = append(current, id)
		}
		origUpdate := lib.platform.updateIfActive
		lib.platform.updateIfActive = func(h, f, tok uintptr) uintptr {
			current = nil
			res := origUpdate(h, f, tok)
			pushed = append(pushed, current)
			return res
		}

		a := lib.NewAdapter(0x110, false, 1, &platformHandlerStub{}, func(func()) {}, nil)
		defer a.Close()

		if got := a.Children(); got != 0x101 {
			t.Fatalf("Children = %#x, want 0x101", got)
		}
		if !a.nativeReady || a.Pending() {
			t.Fatalf("Placeholder state mismatch: nativeReady=%v pending=%v", a.nativeReady, a.Pending())
		}

		btn1 := &platform.AXNode{ID: "btn1", Role: "button", Label: "One", Checked: -1}
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{btn1},
		})
		a.Update()
		if len(pushed) != 1 || !slices.Contains(pushed[0], rootID) || a.Pending() {
			t.Fatalf("first Placeholder Update failed: pushed=%v pending=%v", pushed, a.Pending())
		}

		btn1ID := a.mapper.byKey[nodeKey{id: "btn1"}].node.id
		if !slices.Contains(pushed[0], btn1ID) {
			t.Fatalf("first Placeholder Update missed child %d: %v", btn1ID, pushed[0])
		}

		// Subsequent incremental Update pushes deltas cleanly without re-querying.
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{{ID: "btn2", Role: "button", Label: "Two", Checked: -1}},
		})
		a.Update()
		btn2ID := a.mapper.byKey[nodeKey{id: "btn2"}].node.id
		if len(pushed) != 2 || !slices.Contains(pushed[1], btn2ID) || a.Pending() {
			t.Fatalf("incremental Update failed: pushed=%v pending=%v", pushed, a.Pending())
		}
	})

	t.Run("activateUpdate-TextLines-SetRoot-nil-resets-mapper-to-Placeholder", func(t *testing.T) {
		var pushed []uint64
		var activateResult uintptr
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		lib.common.updatePush = func(_ uintptr, id uint64, _ uintptr) {
			pushed = append(pushed, id)
		}
		lib.platform.viewChildren = func(_, _, token uintptr) uintptr {
			activateResult = activateUpdate(lib, token)
			return 0x101
		}
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			_ = buildUpdate(lib, token)
			return 0
		}

		var a *Adapter
		var reentered bool
		h := &textLinesTestHandler{
			text: platform.AccessibleText{
				ID:   "notes",
				Text: "abc",
				Lines: []platform.TextLine{
					{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
				},
			},
		}
		h.onTextLines = func(string) {
			if !reentered {
				reentered = true
				a.SetRoot(nil)
			}
		}

		a = lib.NewAdapter(0x111, true, 1, h, func(func()) {}, func() {
			a.SetRoot(&platform.AXNode{
				ID: "win", Role: "window", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
				},
			})
		})
		defer a.Close()

		if got := a.Children(); got != 0x101 {
			t.Fatalf("Children = %#x, want 0x101", got)
		}
		if !reentered || activateResult != 0 || !a.nativeReady || a.mapper.byID != nil || a.mapper.byKey != nil {
			t.Fatalf("reentrant SetRoot(nil) during activateUpdate did not reset to Placeholder: reentered=%v res=%#x nativeReady=%v mapperNil=%v",
				reentered, activateResult, a.nativeReady, a.mapper.byID == nil && a.mapper.byKey == nil)
		}
		if !a.Pending() {
			t.Fatal("Pending() = false after reentrant SetRoot(nil) dirty state")
		}

		// Recover via next SetRoot + Update without needing another query.
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{{ID: "ok", Role: "button", Label: "OK", Checked: -1}},
		})
		pushed = nil
		a.Update()
		okID := a.mapper.byKey[nodeKey{id: "ok"}].node.id
		if !slices.Contains(pushed, rootID) || !slices.Contains(pushed, okID) || a.Pending() {
			t.Fatalf("recovery Update after Placeholder reset failed: pushed=%v ok=%d pending=%v",
				pushed, okID, a.Pending())
		}
	})

	t.Run("activateUpdate-TextLines-SetRoot-nil-then-latest", func(t *testing.T) {
		var pushed []uint64
		var activateResult uintptr
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		lib.common.updatePush = func(_ uintptr, id uint64, _ uintptr) {
			pushed = append(pushed, id)
		}
		lib.platform.viewChildren = func(_, _, token uintptr) uintptr {
			activateResult = activateUpdate(lib, token)
			return 0x101
		}
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			_ = buildUpdate(lib, token)
			return 0
		}

		var a *Adapter
		var reentered bool
		h := &textLinesTestHandler{
			text: platform.AccessibleText{
				ID:   "notes",
				Text: "abc",
				Lines: []platform.TextLine{
					{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
				},
			},
		}
		h.onTextLines = func(string) {
			if !reentered {
				reentered = true
				a.SetRoot(nil)
				a.SetRoot(&platform.AXNode{
					ID: "win", Role: "window", Label: "Latest", Checked: -1,
					Children: []*platform.AXNode{{ID: "btn", Role: "button", Label: "Done", Checked: -1}},
				})
			}
		}

		a = lib.NewAdapter(0x112, true, 1, h, func(func()) {}, func() {
			a.SetRoot(&platform.AXNode{
				ID: "win", Role: "window", Label: "First", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
				},
			})
		})
		defer a.Close()

		if got := a.Children(); got != 0x101 {
			t.Fatalf("Children = %#x, want 0x101", got)
		}
		if !reentered || activateResult == 0 || !a.nativeReady || !a.Pending() {
			t.Fatalf("activateUpdate SetRoot(nil)+SetRoot(latest) state mismatch: reentered=%v res=%#x nativeReady=%v pending=%v",
				reentered, activateResult, a.nativeReady, a.Pending())
		}

		// Follow-up Update flushes the replacement Latest root and clears Pending().
		pushed = nil
		a.Update()
		btnID := a.mapper.byKey[nodeKey{id: "btn"}].node.id
		if !slices.Contains(pushed, rootID) || !slices.Contains(pushed, btnID) || a.Pending() {
			t.Fatalf("follow-up Update did not deliver Latest: pushed=%v btn=%d pending=%v",
				pushed, btnID, a.Pending())
		}
	})
}

func TestMacOSAdapterPendingMatchesUpdatePredicate(t *testing.T) {
	lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
	var a *Adapter

	var buildingPending, nativePending, inQueryNativePending bool
	var nestedDuringBuild, nestedDuringNative, nestedDuringQuery int
	var updateCount int
	var injectInNative bool

	origUpdateIfActive := lib.platform.updateIfActive
	lib.platform.updateIfActive = func(h, f, tok uintptr) uintptr {
		res := origUpdateIfActive(h, f, tok)
		if injectInNative {
			injectInNative = false
			a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "InNative", Checked: -1})
			nativePending = a.Pending()
			before := updateCount
			a.Update()
			nestedDuringNative = updateCount - before
		}
		updateCount++
		return res
	}

	var inQueryFocusPending, inQueryPostDirty bool
	var queryFocusBeforeBuild bool
	h := &textLinesTestHandler{
		text: platform.AccessibleText{
			ID:   "notes",
			Text: "abc",
			Lines: []platform.TextLine{
				{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
			},
		},
	}
	var hookBuild, hookQuery bool
	h.onTextLines = func(string) {
		if hookBuild {
			hookBuild = false
			a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Building", Checked: -1})
			buildingPending = a.Pending()
			before := updateCount
			a.Update()
			nestedDuringBuild = updateCount - before
		} else if hookQuery {
			hookQuery = false
			a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "QueryTextLines", Checked: -1})
			a.SetFocused(true)
			inQueryNativePending = a.Pending()
			before := updateCount
			a.Update()
			nestedDuringQuery = updateCount - before
		}
	}

	a = lib.NewAdapter(0x120, false, 1, h, func(func()) {}, func() {
		a.SetFocused(true)
		inQueryFocusPending = a.Pending()
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Activate", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
			},
		})
		queryFocusBeforeBuild = a.focusDirty
		hookQuery = true
	})
	defer a.Close()

	// Query path: both inQuery-only (onActivate) and inQuery+inNative (activateUpdate TextLines)
	// keep Pending() false while active reentrant guards hold; exit exposes Pending() == true.
	if got := a.Children(); got != 0x101 {
		t.Fatalf("Children = %#x, want 0x101", got)
	}
	inQueryPostDirty = a.Pending()
	if !queryFocusBeforeBuild || inQueryFocusPending || inQueryNativePending || nestedDuringQuery != 0 {
		t.Fatalf("query Pending guard failed: focusBeforeBuild=%v focusPending=%v nativePending=%v nested=%d",
			queryFocusBeforeBuild, inQueryFocusPending, inQueryNativePending, nestedDuringQuery)
	}
	if !inQueryPostDirty {
		t.Fatal("Pending() remained false after query unwind despite staged TextLines updates")
	}
	a.Update()
	if a.Pending() {
		t.Fatal("Update did not clear Pending() after query unwind")
	}

	// building == true during Update() -> TextLines keeps Pending() false until Update finishes.
	hookBuild = true
	a.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "OuterBuild", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
		},
	})
	a.Update()
	if buildingPending || nestedDuringBuild != 0 || !a.Pending() {
		t.Fatalf("building Pending guard mismatch: buildingPending=%v nested=%d postPending=%v",
			buildingPending, nestedDuringBuild, a.Pending())
	}
	a.Update()
	if a.Pending() {
		t.Fatal("Update did not drain root staged during building")
	}

	// inNative > 0 during updateIfActive keeps Pending() false until Update finishes.
	injectInNative = true
	a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "OuterNative", Checked: -1})
	a.Update()
	if nativePending || nestedDuringNative != 0 || !a.Pending() {
		t.Fatalf("inNative Pending guard mismatch: nativePending=%v nested=%d postPending=%v",
			nativePending, nestedDuringNative, a.Pending())
	}
	a.Update()
	if a.Pending() {
		t.Fatal("Update did not drain root staged during inNative")
	}
}

func TestMacOSQueuedActions(t *testing.T) {
	lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
	h := &queuedActionHandler{}
	a := lib.NewAdapter(7, true, 1, h, h.post, nil)
	defer a.Close()
	a.Children()
	testQueuedActions(t, h, &a.mapper, func(root *platform.AXNode) {
		a.SetRoot(root)
		a.Update()
	}, func(request *nativeActionRequest) {
		handleAction(lib, request, a.token)
	})
}

func TestMacOSBuildUpdateRejectsUnstagedAndPreparePanicCleansUp(t *testing.T) {
	t.Run("unstaged-buildUpdate-returns-minimal-without-preparing", func(t *testing.T) {
		var updateNewCalls, treeNewCalls, textCalls int
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		stubCommonProcedures(&lib.common)
		lib.common.updateNew = func(uintptr, uint64) uintptr {
			updateNewCalls++
			return 0x5151
		}
		lib.common.treeNew = func(uint64) uintptr {
			treeNewCalls++
			return 0x5152
		}
		h := &textLinesTestHandler{onTextLines: func(string) { textCalls++ }}
		a := lib.NewAdapter(0x91, true, 1, h, func(func()) {}, nil)
		defer a.Close()
		a.Children()
		a.SetRoot(windowTree(&platform.AXNode{ID: "tf", Role: "textfield", Label: "Notes", Value: "hi", Focused: true, Checked: -1}))
		a.stagedUpdate = nil

		if got := buildUpdate(lib, a.token); got != 0x5151 || updateNewCalls != 1 || treeNewCalls != 1 || textCalls != 0 {
			t.Fatalf("unstaged buildUpdate = %#x updateNew=%d treeNew=%d textCalls=%d, want 0x5151/1/1/0",
				got, updateNewCalls, treeNewCalls, textCalls)
		}
	})

	t.Run("prepareUpdate-panic-restores-building-and-clears-closed-mapper", func(t *testing.T) {
		lib, _, _, _ := newStubMacOSLibrary(nil, nil, nil)
		var a *Adapter
		h := &textLinesTestHandler{onTextLines: func(string) {
			a.Close()
			panic("boom")
		}}
		a = lib.NewAdapter(0x92, true, 1, h, func(func()) {}, nil)
		a.Children()
		a.SetRoot(windowTree(&platform.AXNode{ID: "tf", Role: "textfield", Label: "Notes", Value: "hi", Focused: true, Checked: -1}))

		var recovered any
		func() {
			defer func() { recovered = recover() }()
			a.Update()
		}()
		if recovered != "boom" || a.building || a.mapper.byID != nil || a.stagedUpdate != nil {
			t.Fatalf("panic cleanup mismatch: recovered=%v building=%v byID=%v staged=%v",
				recovered, a.building, a.mapper.byID != nil, a.stagedUpdate != nil)
		}
	})

	t.Run("zero-value-and-nil-library-close", func(t *testing.T) {
		var zero Adapter
		zero.Close()
		var noLib Adapter
		noLib.leaseOpen(1)
		noLib.Close()
		if noLib.handle != 0 {
			t.Fatalf("handle remained %#x after Close", noLib.handle)
		}
	})
}
