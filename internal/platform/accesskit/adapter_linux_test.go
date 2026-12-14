//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"image"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type unixActionRecorder struct {
	platform.Handler
	pressed []string
}

func (r *unixActionRecorder) AXAction(id, action string) {
	if action == "press" {
		r.pressed = append(r.pressed, id)
	}
}

func TestUnixPublicationEpoch(t *testing.T) {
	var lib Library
	var freed []uintptr
	var updates int
	var focusHandle, boundsHandle uintptr
	var gotFocus bool
	var gotOuter, gotInner rect
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }
	lib.platform.updateIfActive = func(_, _, _ uintptr) { updates++ }
	lib.platform.updateWindowFocus = func(handle uintptr, focused bool) { focusHandle, gotFocus = handle, focused }
	lib.platform.setWindowBounds = func(handle uintptr, outer, inner rect) {
		boundsHandle, gotOuter, gotInner = handle, outer, inner
	}
	var posted []func()
	post := func(fn func()) { posted = append(posted, fn) }
	drain := func() {
		for _, run := range posted {
			run()
		}
		posted = nil
	}
	var changed int
	h := &unixActionRecorder{}
	a := lib.NewUnixAdapter(h, 1, post, func() { changed++ }, nil)
	defer a.Close()
	monitor := &registryMonitor{stop: func() {}}
	a.monitor = monitor
	r := a.registration
	root := windowTree(&platform.AXNode{ID: "button", Role: "button", Actions: []string{"press"}, Checked: -1})
	a.SetRoot(root)
	a.Update()
	if a.Publishes() || a.root != nil || updates != 0 {
		t.Fatal("inactive adapter accepted a tree")
	}
	notifyUnixPublication(r.token, true)
	drain()
	monitor.notify(0, true)
	drain()
	if a.registration != r || a.Publishes() || changed != 0 || len(freed) != 0 {
		t.Fatal("adapter did not stay Pending without listeners")
	}
	monitor.notify(1, true)
	drain()
	if !a.Publishes() || changed != 1 {
		t.Fatal("activation did not open publication")
	}
	a.SetRoot(root)
	a.mapper.update(root, nil)
	a.activeEpoch = a.nativeEpoch
	a.SetFocused(true)
	a.SetWindowBounds(image.Rect(-25, -30, 420, 310), image.Rect(-20, -15, 410, 300))
	oldID := a.mapper.byKey[nodeKey{id: "button"}].node.id
	oldEpoch := a.publishing
	oldAction := actionRequest{target: oldID, action: actionClick}
	a.perform(r, oldEpoch, oldAction)
	if len(h.pressed) != 1 {
		t.Fatal("current action was rejected")
	}
	monitor.notify(0, true)
	monitor.notify(1, true)
	drain()
	if a.registration != r || !a.Publishes() || changed != 1 {
		t.Fatal("a stale zero snapshot restarted the adapter")
	}
	monitor.notify(0, true)
	post(func() { a.perform(r, oldEpoch, oldAction) })
	drain()
	newRegistration := a.registration
	if changed != 2 || a.Publishes() || a.root != nil || a.mapper.byID != nil || len(h.pressed) != 1 ||
		newRegistration == r || len(freed) != 1 || freed[0] != r.token {
		t.Fatal("rebuild retained an old publication or performed a stale action")
	}
	if focusHandle != newRegistration.token || !gotFocus || boundsHandle != newRegistration.token ||
		gotOuter != (rect{-25, -30, 420, 310}) || gotInner != (rect{-20, -15, 410, 300}) {
		t.Fatal("replacement missed the focus or bounds")
	}
	notifyUnixPublication(newRegistration.token, true)
	drain()
	monitor.notify(0, true)
	drain()
	if a.registration != newRegistration || a.Publishes() || changed != 2 || len(freed) != 1 {
		t.Fatal("Pending replacement reopened or restarted without listeners")
	}
	monitor.notify(1, true)
	drain()
	if !a.Publishes() || changed != 3 {
		t.Fatal("failed to open the replacement when a listener returned")
	}
	a.mapper.update(root, nil)
	newID := a.mapper.byKey[nodeKey{id: "button"}].node.id
	if newID <= oldID {
		t.Fatalf("node ID reused: %d -> %d", oldID, newID)
	}
	epoch := a.publishing
	post(func() { a.perform(newRegistration, epoch, actionRequest{target: newID, action: actionClick}) })
	notifyUnixPublication(newRegistration.token, false)
	a.Close()
	drain()
	notifyUnixPublication(newRegistration.token, true)
	if len(freed) != 2 || freed[1] != newRegistration.token || len(posted) != 0 || a.Publishes() || len(h.pressed) != 1 {
		t.Fatal("closed adapter retained callbacks or publication")
	}
}

func TestUnixAdapterTextLinesCloseAbortsBeforeNative(t *testing.T) {
	for _, tc := range []struct {
		name      string
		focused   bool
		hookClose func(*textLinesTestHandler, *UnixAdapter)
	}{
		{
			name:    "focused-TextLines",
			focused: true,
			hookClose: func(h *textLinesTestHandler, a *UnixAdapter) {
				h.onTextLines = func(string) { a.Close() }
			},
		},
		{
			name:    "unfocused-UnfocusedTextLines",
			focused: false,
			hookClose: func(h *textLinesTestHandler, a *UnixAdapter) {
				h.onUnfocusedTL = func(string) { a.Close() }
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lib Library
			stubCommonProcedures(&lib.common)
			var freed []uintptr
			var updateCalls, updateNewCalls int
			lib.common.updateNew = func(uintptr, uint64) uintptr {
				updateNewCalls++
				return 0x7001
			}
			lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
			lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }
			lib.platform.updateIfActive = func(_, _, _ uintptr) { updateCalls++ }
			lib.platform.updateWindowFocus = func(uintptr, bool) {}

			var posted []func()
			post := func(fn func()) { posted = append(posted, fn) }
			drain := func() {
				for len(posted) > 0 {
					q := posted
					posted = nil
					for _, fn := range q {
						fn()
					}
				}
			}

			h := &textLinesTestHandler{
				text: platform.AccessibleText{
					ID:    "notes",
					Text:  "abc",
					Lines: []platform.TextLine{{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}}},
				},
				unfocused: platform.UnfocusedText{Text: "abc"},
			}
			a := lib.NewUnixAdapter(h, 1, post, func() {}, nil)
			tc.hookClose(h, a)
			monitor := &registryMonitor{stop: func() {}}
			a.monitor = monitor
			r := a.registration
			notifyUnixPublication(r.token, true)
			drain()
			monitor.notify(1, true)
			drain()
			if !a.Publishes() {
				t.Fatal("failed to activate unix adapter")
			}

			root := windowTree(&platform.AXNode{
				ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: tc.focused,
			})
			a.SetRoot(root)
			a.Update()

			if updateCalls != 0 || updateNewCalls != 0 {
				t.Fatalf("entered native update after Close inside TextLines: update=%d updateNew=%d", updateCalls, updateNewCalls)
			}
			if len(freed) != 1 || freed[0] != r.token {
				t.Fatalf("freeAdapter = %v, want [%#x]", freed, r.token)
			}
			if _, exists := unixAdapterTokens.Load(r.token); exists {
				t.Fatal("closed adapter token remained in unixAdapterTokens")
			}
			a.Close()
			if len(freed) != 1 {
				t.Fatalf("duplicate Close freed twice: freed=%v", freed)
			}
		})
	}
}

func TestUnixAdapterCloseDuringNativeDefersFree(t *testing.T) {
	t.Run("updateIfActive-close", func(t *testing.T) {
		var lib Library
		stubCommonProcedures(&lib.common)
		var freed []uintptr
		var freedMidNative int
		var factoryResult uintptr
		var a *UnixAdapter

		lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
		lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }
		lib.platform.updateWindowFocus = func(uintptr, bool) {}
		lib.platform.updateIfActive = func(_, _, token uintptr) {
			factoryResult = buildUnixUpdate(token)
			oldReg := a.registration
			a.Close()
			a.Close()
			a.registryChanged(oldReg)
			a.registryChanged(nil)
			freedMidNative = len(freed)
		}

		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				q := posted
				posted = nil
				for _, fn := range q {
					fn()
				}
			}
		}

		a = lib.NewUnixAdapter(&unixActionRecorder{}, 1, post, func() {}, nil)
		monitor := &registryMonitor{stop: func() {}}
		a.monitor = monitor
		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		monitor.notify(1, true)
		drain()

		a.SetRoot(windowTree(&platform.AXNode{ID: "button", Role: "button", Checked: -1}))
		a.Update()

		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called inside updateIfActive: freedMidNative=%d", freedMidNative)
		}
		if factoryResult == 0 {
			t.Fatal("buildUnixUpdate returned null during reentrant Close")
		}
		if len(freed) != 1 || freed[0] != r.token {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, r.token)
		}
		if _, exists := unixAdapterTokens.Load(r.token); exists {
			t.Fatal("closed adapter token remained in unixAdapterTokens after unwind")
		}
		drain()
		if len(freed) != 1 || a.Publishes() {
			t.Fatalf("post-unwind callbacks revived closed adapter: freed=%v publishes=%v", freed, a.Publishes())
		}
	})

	t.Run("updateIfActive-close-before-factory", func(t *testing.T) {
		var lib Library
		stubCommonProcedures(&lib.common)
		var freed []uintptr
		var freedMidNative int
		var factoryResult uintptr
		var a *UnixAdapter

		lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
		lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }
		lib.platform.updateWindowFocus = func(uintptr, bool) {}
		lib.platform.updateIfActive = func(_, _, token uintptr) {
			a.Close()
			freedMidNative = len(freed)
			// Factory called after reentrant Close must still find pending token
			// and return a non-null fallback owned update without touching Go handler.
			factoryResult = buildUnixUpdate(token)
		}

		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				q := posted
				posted = nil
				for _, fn := range q {
					fn()
				}
			}
		}

		a = lib.NewUnixAdapter(&unixActionRecorder{}, 1, post, func() {}, nil)
		monitor := &registryMonitor{stop: func() {}}
		a.monitor = monitor
		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		monitor.notify(1, true)
		drain()

		a.SetRoot(windowTree(&platform.AXNode{ID: "button", Role: "button", Checked: -1}))
		a.Update()

		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called inside updateIfActive: freedMidNative=%d", freedMidNative)
		}
		if factoryResult == 0 {
			t.Fatal("buildUnixUpdate returned null when called after reentrant Close inside updateIfActive")
		}
		if len(freed) != 1 || freed[0] != r.token {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, r.token)
		}
		if _, exists := unixAdapterTokens.Load(r.token); exists {
			t.Fatal("token remained in unixAdapterTokens after unwind")
		}
	})

	for _, tc := range []struct {
		name    string
		trigger func(*Library, *UnixAdapter, *int, *[]uintptr)
	}{
		{
			name: "updateWindowFocus-close",
			trigger: func(lib *Library, a *UnixAdapter, freedMid *int, freed *[]uintptr) {
				a.publishedFocus = true
				lib.platform.updateWindowFocus = func(uintptr, bool) {
					a.Close()
					*freedMid = len(*freed)
				}
				a.SetFocused(false)
			},
		},
		{
			name: "setWindowBounds-close",
			trigger: func(lib *Library, a *UnixAdapter, freedMid *int, freed *[]uintptr) {
				lib.platform.setWindowBounds = func(uintptr, rect, rect) {
					a.Close()
					*freedMid = len(*freed)
				}
				a.SetWindowBounds(image.Rect(0, 0, 100, 100), image.Rect(0, 0, 100, 100))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lib Library
			stubCommonProcedures(&lib.common)
			var freed []uintptr
			var freedMid int
			lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
			lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }

			a := lib.NewUnixAdapter(&unixActionRecorder{}, 1, func(func()) {}, func() {}, nil)
			tok := a.registration.token
			tc.trigger(&lib, a, &freedMid, &freed)

			if freedMid != 0 {
				t.Fatalf("freeAdapter called during native call: freedMid=%d", freedMid)
			}
			if len(freed) != 1 || freed[0] != tok {
				t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, tok)
			}
			if _, exists := unixAdapterTokens.Load(tok); exists {
				t.Fatal("token remained in unixAdapterTokens after unwind")
			}
		})
	}
}

type unixMultiFieldHandler struct {
	platform.Handler
	onTextLines func(id string)
}

func (h *unixMultiFieldHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if h.onTextLines != nil {
		h.onTextLines(id)
	}
	return platform.AccessibleText{
		ID:    id,
		Text:  "ab",
		Lines: []platform.TextLine{{ID: 1, Start: 0, End: 2, Width: 16, Height: 14, Clusters: []int{1, 1}, WordStarts: []int{0}}},
	}, true
}

func (h *unixMultiFieldHandler) UnfocusedTextLines(id string, _ platform.UnfocusedText) (platform.UnfocusedText, bool) {
	if h.onTextLines != nil {
		h.onTextLines(id)
	}
	return platform.UnfocusedText{Text: "ab"}, true
}

func TestUnixAdapterMultiFieldCloseDuringBuildAndDeferredBounds(t *testing.T) {
	t.Run("close-inside-first-of-multiple-textfields-no-nil-panic-and-keeps-next", func(t *testing.T) {
		var lib Library
		stubCommonProcedures(&lib.common)
		var freed []uintptr
		lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
		lib.platform.freeAdapter = func(handle uintptr) { freed = append(freed, handle) }
		lib.platform.updateWindowFocus = func(uintptr, bool) {}
		lib.platform.updateIfActive = func(_, _, _ uintptr) {}

		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				q := posted
				posted = nil
				for _, fn := range q {
					fn()
				}
			}
		}

		var a *UnixAdapter
		var calls int
		h := &unixMultiFieldHandler{
			onTextLines: func(id string) {
				calls++
				if calls == 1 {
					a.Close()
				}
			},
		}
		a = lib.NewUnixAdapter(h, 1, post, func() {}, nil)
		monitor := &registryMonitor{stop: func() {}}
		a.monitor = monitor
		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		monitor.notify(1, true)
		drain()

		root := &platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "tf1", Role: "textfield", Label: "One", Value: "ab", Checked: -1, Focused: true},
				{ID: "tf2", Role: "textfield", Label: "Two", Value: "ab", Checked: -1},
			},
		}
		a.SetRoot(root)
		a.Update()

		nextAfterClose := a.mapper.next
		if len(freed) != 1 || freed[0] != r.token || nextAfterClose <= 1 {
			t.Fatalf("multi-field close state invalid: freed=%v next=%d calls=%d", freed, nextAfterClose, calls)
		}
		if a.mapper.byID != nil {
			t.Fatal("mapper was not reset after prepareUnixUpdate finished")
		}
	})

	t.Run("SetWindowBounds-during-inNative-and-building-flushes-at-safepoint", func(t *testing.T) {
		var lib Library
		stubCommonProcedures(&lib.common)
		var boundsSent []struct {
			handle       uintptr
			outer, inner rect
		}
		var posted []func()
		post := func(fn func()) { posted = append(posted, fn) }
		drain := func() {
			for len(posted) > 0 {
				q := posted
				posted = nil
				for _, fn := range q {
					fn()
				}
			}
		}

		var a *UnixAdapter
		lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
		lib.platform.freeAdapter = func(uintptr) {}
		lib.platform.updateWindowFocus = func(uintptr, bool) {}
		lib.platform.setWindowBounds = func(handle uintptr, outer, inner rect) {
			boundsSent = append(boundsSent, struct {
				handle       uintptr
				outer, inner rect
			}{handle, outer, inner})
		}
		lib.platform.updateIfActive = func(_, _, _ uintptr) {
			before := len(boundsSent)
			a.SetWindowBounds(image.Rect(1, 2, 300, 200), image.Rect(5, 25, 295, 195))
			if len(boundsSent) != before {
				t.Errorf("setWindowBounds ran while inNative>0: before=%d after=%d", before, len(boundsSent))
			}
		}

		h := &unixMultiFieldHandler{
			onTextLines: func(string) {
				before := len(boundsSent)
				a.SetWindowBounds(image.Rect(10, 20, 500, 400), image.Rect(15, 45, 495, 395))
				if len(boundsSent) != before {
					t.Errorf("setWindowBounds ran while building==true: before=%d after=%d", before, len(boundsSent))
				}
			},
		}
		a = lib.NewUnixAdapter(h, 1, post, func() {}, nil)
		monitor := &registryMonitor{stop: func() {}}
		a.monitor = monitor
		r := a.registration
		notifyUnixPublication(r.token, true)
		drain()
		monitor.notify(1, true)
		drain()

		a.SetRoot(windowTree(&platform.AXNode{ID: "tf1", Role: "textfield", Label: "One", Value: "ab", Checked: -1, Focused: true}))
		a.Update()

		if len(boundsSent) != 2 || boundsSent[0].outer != (rect{10, 20, 500, 400}) || boundsSent[1].outer != (rect{1, 2, 300, 200}) {
			t.Fatalf("deferred bounds flushes = %+v, want [10..500] then [1..300]", boundsSent)
		}
	})
}

type unixTextTrapHandler struct {
	platform.Handler
	textCalls int
}

func (h *unixTextTrapHandler) TextLines(string) (platform.AccessibleText, bool) {
	h.textCalls++
	return platform.AccessibleText{}, false
}

func TestUnixAdapterAnnounceGatingAndDoubleStep(t *testing.T) {
	type pushedNode struct {
		id       uint64
		role     role
		label    string
		readOnly bool
		live     *live
		children []uint64
	}
	var lib Library
	var nextHandle uintptr = 0x100
	nodesByHandle := map[uintptr]*pushedNode{}
	var batches [][]pushedNode
	var curBatch []pushedNode

	lib.common.nodeNew = func(r role) uintptr {
		nextHandle++
		nodesByHandle[nextHandle] = &pushedNode{role: r}
		return nextHandle
	}
	lib.common.setBounds = func(uintptr, rect) {}
	lib.common.setTransform = func(uintptr, affine) {}
	lib.common.setLabel = func(h uintptr, ptr *byte, n uintptr) {
		nodesByHandle[h].label = string(unsafe.Slice(ptr, int(n)))
	}
	lib.common.setValue = func(uintptr, *byte, uintptr) {}
	lib.common.setReadOnly = func(h uintptr) { nodesByHandle[h].readOnly = true }
	lib.common.setLive = func(h uintptr, l live) {
		nodesByHandle[h].live = &l
	}
	lib.common.setChildren = func(h uintptr, count uintptr, ptr *uint64) {
		if count > 0 && ptr != nil {
			nodesByHandle[h].children = append([]uint64(nil), unsafe.Slice(ptr, int(count))...)
		}
	}
	lib.common.addAction = func(uintptr, action) {}
	lib.common.treeNew = func(uint64) uintptr { return 1 }
	lib.common.updateNew = func(uintptr, uint64) uintptr {
		curBatch = nil
		return 1
	}
	lib.common.updateSetTree = func(uintptr, uintptr) {}
	lib.common.updatePush = func(_ uintptr, id uint64, native uintptr) {
		pn := *nodesByHandle[native]
		pn.id = id
		curBatch = append(curBatch, pn)
	}

	var updateCalls int
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	lib.platform.freeAdapter = func(uintptr) {}
	lib.platform.updateIfActive = func(_, _, token uintptr) {
		updateCalls++
		buildUnixUpdate(token)
		batches = append(batches, curBatch)
	}
	lib.platform.updateWindowFocus = func(uintptr, bool) {}
	lib.platform.setWindowBounds = func(uintptr, rect, rect) {}

	var posted []func()
	post := func(fn func()) { posted = append(posted, fn) }
	drain := func() {
		for _, fn := range posted {
			fn()
		}
		posted = nil
	}

	h := &unixTextTrapHandler{}
	a := lib.NewUnixAdapter(h, 1, post, func() {}, nil)
	defer a.Close()
	monitor := &registryMonitor{stop: func() {}}
	a.monitor = monitor
	r := a.registration

	// Inactive: Announce is a zero-allocation skip.
	allocs := testing.AllocsPerRun(100, func() {
		a.Announce("Ignored", false)
	})
	if allocs != 0 || updateCalls != 0 {
		t.Fatalf("inactive UnixAdapter.Announce allocs=%v updates=%d, want 0/0", allocs, updateCalls)
	}

	findPushed := func(batch []pushedNode, id uint64) (pushedNode, bool) {
		for _, pn := range batch {
			if pn.id == id {
				return pn, true
			}
		}
		return pushedNode{}, false
	}

	// Activate with listener, enqueue announcement BEFORE SetRoot, then publish:
	// initial Update must build the initial tree cleanly, and flushAnnouncements
	// must deliver the queued announcement in a second incremental update.
	notifyUnixPublication(r.token, true)
	drain()
	monitor.notify(1, true)
	drain()
	a.Announce("Queued before root", false)
	if updateCalls != 0 || !a.mapper.hasPendingAnnouncement() {
		t.Fatalf("pre-root Announce: calls=%d pending=%v, want 0/true", updateCalls, a.mapper.hasPendingAnnouncement())
	}
	root := windowTree(
		&platform.AXNode{ID: "btn", Role: "button", Label: "OK", Checked: -1},
		&platform.AXNode{ID: "field", Role: "textfield", Label: "Input", Value: "hi", Focused: true, Checked: -1},
	)
	a.SetRoot(root)
	a.Update()
	if updateCalls != 2 || len(batches) != 2 || h.textCalls == 0 {
		t.Fatalf("initial Update with pre-root announcement: calls=%d batches=%d textCalls=%d, want 2/2/>0",
			updateCalls, len(batches), h.textCalls)
	}
	if field, ok := findPushed(batches[0], a.mapper.id("field")); !ok || !field.readOnly {
		t.Fatalf("initial read-only field: ok=%v %+v", ok, field)
	}
	preSlotID := a.mapper.announce.id
	if _, inInit := findPushed(batches[0], preSlotID); inInit {
		t.Fatal("initial tree batch consumed pre-root announcement")
	}
	preSlotNode, ok := findPushed(batches[1], preSlotID)
	if !ok || preSlotNode.label != "Queued before root" || preSlotNode.live == nil || *preSlotNode.live != livePolite {
		t.Fatalf("unexpected pre-root delta slot node: ok=%v %+v", ok, preSlotNode)
	}
	batches = nil
	textBefore := h.textCalls

	// First polite announcement after initial tree -> 1 updateIfActive, slot-only without TextLines.
	a.Announce("Saved", false)
	if updateCalls != 3 || len(batches) != 1 || h.textCalls != textBefore {
		t.Fatalf("first Announce: calls=%d batches=%d textCalls=%d->%d", updateCalls, len(batches), textBefore, h.textCalls)
	}
	slotID := a.mapper.announce.id
	if slotID != preSlotID {
		t.Fatalf("slotID changed unexpectedly: %d -> %d", preSlotID, slotID)
	}
	slotNode, ok := findPushed(batches[0], slotID)
	if !ok || slotNode.role != roleStatus || slotNode.label != "Saved" || slotNode.live == nil || *slotNode.live != livePolite {
		t.Fatalf("unexpected first slot node: ok=%v %+v", ok, slotNode)
	}

	// Same-text repeat -> 2 independent updateIfActive calls (clear then exact re-emit).
	batches = nil
	a.Announce("Saved", true)
	if updateCalls != 5 || len(batches) != 2 || h.textCalls != textBefore {
		t.Fatalf("repeat Announce: calls=%d batches=%d textCalls=%d->%d", updateCalls, len(batches), textBefore, h.textCalls)
	}
	clearNode, ok := findPushed(batches[0], slotID)
	if !ok || clearNode.label != "" || clearNode.live == nil || *clearNode.live != liveOff {
		t.Fatalf("repeat clear step = ok=%v %+v", ok, clearNode)
	}
	reemitNode, ok := findPushed(batches[1], slotID)
	if !ok || reemitNode.label != "Saved" || reemitNode.live == nil || *reemitNode.live != liveAssertive {
		t.Fatalf("repeat reemit step = ok=%v %+v", ok, reemitNode)
	}

	// Reset clears announce slot and keeps next monotonic on reactivation.
	monitor.notify(0, true)
	drain()
	if a.mapper.announce.id != 0 {
		t.Fatalf("reset did not clear announce slot: %+v", a.mapper.announce)
	}

	// Re-activate the replacement registration token on the bus, confirm
	// Publishes() == true, verify ClearAnnouncements discards a pre-root queued
	// announcement before SetRoot (simulating Hide() on X11/Wayland), and then
	// simulate Rust updateIfActive returning without invoking factory during an
	// async deactivation race: flushAnnouncements must exit cleanly after one probe.
	notifyUnixPublication(a.registration.token, true)
	drain()
	monitor.notify(1, true)
	drain()
	if !a.Publishes() {
		t.Fatal("failed to reactivate replacement registration")
	}
	a.Announce("Stale before hide", false)
	if !a.mapper.hasPendingAnnouncement() {
		t.Fatal("expected pre-root queued announcement before Hide/ClearAnnouncements")
	}
	a.ClearAnnouncements()
	if a.mapper.hasPendingAnnouncement() {
		t.Fatal("ClearAnnouncements left pre-root announcement queued")
	}
	batches = nil
	callsBeforeInit := updateCalls
	a.SetRoot(root)
	a.Update()
	if updateCalls != callsBeforeInit+1 || len(batches) != 1 || a.mapper.announce.id != 0 {
		t.Fatalf("post-clear initial Update: calls=%d->%d batches=%d slotID=%d, want +1/1/0",
			callsBeforeInit, updateCalls, len(batches), a.mapper.announce.id)
	}
	noopCalls := 0
	origUpdateIfActive := lib.platform.updateIfActive
	lib.platform.updateIfActive = func(_, _, _ uintptr) {
		noopCalls++
	}
	defer func() { lib.platform.updateIfActive = origUpdateIfActive }()
	a.Announce("Async deactivated", false)
	if noopCalls != 1 || a.announceOnly || len(a.mapper.announce.queue) != 1 {
		t.Fatalf("stale updateIfActive probe: calls=%d announceOnly=%v queue=%d, want 1/false/1",
			noopCalls, a.announceOnly, len(a.mapper.announce.queue))
	}
}

func TestUnixAdapterDirtyTreeAnnounceNoOpPreservesQueue(t *testing.T) {
	type updateBatch struct {
		hasTree bool
		labels  []string
	}
	var lib Library
	var batches []updateBatch
	var curBatch updateBatch
	var nextNode uintptr = 0x8800
	nodeLabels := map[uintptr]string{}
	lib.common.nodeNew = func(role) uintptr {
		nextNode++
		return nextNode
	}
	lib.common.setBounds = func(uintptr, rect) {}
	lib.common.setTransform = func(uintptr, affine) {}
	lib.common.setLabel = func(h uintptr, ptr *byte, n uintptr) {
		nodeLabels[h] = string(unsafe.Slice(ptr, int(n)))
	}
	lib.common.setValue = func(uintptr, *byte, uintptr) {}
	lib.common.setLive = func(uintptr, live) {}
	lib.common.setChildren = func(uintptr, uintptr, *uint64) {}
	lib.common.addAction = func(uintptr, action) {}
	lib.common.treeNew = func(uint64) uintptr { return 1 }
	lib.common.updateNew = func(uintptr, uint64) uintptr {
		curBatch = updateBatch{}
		return 1
	}
	lib.common.updateSetTree = func(uintptr, uintptr) {
		curBatch.hasTree = true
	}
	lib.common.updatePush = func(_ uintptr, _ uint64, native uintptr) {
		if lbl := nodeLabels[native]; lbl != "" {
			curBatch.labels = append(curBatch.labels, lbl)
		}
	}
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	lib.platform.freeAdapter = func(uintptr) {}
	lib.platform.updateIfActive = func(_, _, token uintptr) {
		buildUnixUpdate(token)
		batches = append(batches, curBatch)
	}
	lib.platform.updateWindowFocus = func(uintptr, bool) {}
	lib.platform.setWindowBounds = func(uintptr, rect, rect) {}

	var posted []func()
	post := func(fn func()) { posted = append(posted, fn) }
	drain := func() {
		for len(posted) > 0 {
			fn := posted[0]
			posted = posted[1:]
			fn()
		}
	}

	a := lib.NewUnixAdapter(&unixTextTrapHandler{}, 1, post, func() {}, nil)
	defer a.Close()
	monitor := &registryMonitor{stop: func() {}}
	a.monitor = monitor

	notifyUnixPublication(a.registration.token, true)
	drain()
	monitor.notify(1, true)
	drain()

	root1 := &platform.AXNode{ID: "win", Role: "window", Label: "V1", Checked: -1}
	a.SetRoot(root1)
	a.Update()

	// Dirty the tree with a new child after initial publication, then call Announce
	// while native updateIfActive is a no-op (async deactivation race before factory runs).
	root2 := &platform.AXNode{
		ID: "win", Role: "window", Label: "V2", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn2", Role: "button", Label: "NewChild", Checked: -1},
		},
	}
	a.SetRoot(root2)
	origUpdateIfActive := lib.platform.updateIfActive
	noopCalls := 0
	lib.platform.updateIfActive = func(_, _, _ uintptr) {
		noopCalls++
	}
	a.Announce("Must survive no-op", true)
	if noopCalls != 1 || len(a.mapper.announce.queue) != 1 || a.mapper.announce.publishedMsg != "" || !a.dirty {
		t.Fatalf("dirty-tree no-op consumed announcement or dropped dirty flag: calls=%d queue=%d publishedMsg=%q dirty=%v",
			noopCalls, len(a.mapper.announce.queue), a.mapper.announce.publishedMsg, a.dirty)
	}

	// Restore factory invocation and verify Update first republishes a complete tree
	// (hasTree=true with NewChild) and then flushes the preserved announcement as a delta.
	lib.platform.updateIfActive = origUpdateIfActive
	batches = nil
	a.Update()
	if len(batches) != 2 || !batches[0].hasTree || !slices.Contains(batches[0].labels, "NewChild") ||
		batches[1].hasTree || !slices.Contains(batches[1].labels, "Must survive no-op") ||
		len(a.mapper.announce.queue) != 0 || a.mapper.announce.publishedMsg != "Must survive no-op" {
		t.Fatalf("preserved tree+announcement recovery mismatch: batches=%+v queue=%d publishedMsg=%q",
			batches, len(a.mapper.announce.queue), a.mapper.announce.publishedMsg)
	}

	// Also verify the normal stagedUpdate delta path (dirty tree + Announce with live factory)
	// dequeues and delivers both DeltaChild and the announcement in a single delta factory batch.
	root3 := &platform.AXNode{
		ID: "win", Role: "window", Label: "V3", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn2", Role: "button", Label: "NewChild", Checked: -1},
			{ID: "btn3", Role: "button", Label: "DeltaChild", Checked: -1},
		},
	}
	batches = nil
	a.SetRoot(root3)
	a.Announce("Staged delta announce", false)
	if len(batches) != 1 || batches[0].hasTree ||
		!slices.Contains(batches[0].labels, "DeltaChild") || !slices.Contains(batches[0].labels, "Staged delta announce") ||
		len(a.mapper.announce.queue) != 0 || a.mapper.announce.publishedMsg != "Staged delta announce" {
		t.Fatalf("stagedUpdate single-batch delta+announce mismatch: batches=%+v queue=%d publishedMsg=%q",
			batches, len(a.mapper.announce.queue), a.mapper.announce.publishedMsg)
	}
}

func TestUnixStaticWindowRegainsFocusWithoutFrame(t *testing.T) {
	var lib Library
	stubCommonProcedures(&lib.common)
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	var events []string
	lib.platform.updateWindowFocus = func(_ uintptr, focused bool) {
		if focused {
			events = append(events, "focus")
		} else {
			events = append(events, "blur")
		}
	}
	lib.platform.updateIfActive = func(_, _, token uintptr) {
		buildUnixUpdate(token)
		events = append(events, "tree")
	}
	a := lib.NewUnixAdapter(&unixActionRecorder{}, 1, func(fn func()) { fn() }, func() {}, nil)
	defer a.Close()
	a.registration.epoch.Store(1)
	a.setPublication(1)
	a.SetFocused(true)
	a.SetRoot(windowTree())
	a.Update()
	a.SetFocused(false)
	a.SetFocused(true)
	a.SetFocused(true)
	if want := []string{"tree", "focus", "blur", "focus"}; !slices.Equal(events, want) {
		t.Fatalf("focus without another frame: %v, want %v", events, want)
	}
	a.SetFocused(false)
	a.SetRoot(windowTree())
	a.SetFocused(true)
	a.Update()
	if !slices.Equal(events[4:], []string{"blur", "tree", "focus"}) {
		t.Fatalf("focus overtook a staged tree: %v", events)
	}
}

func TestUnixPublishesRejectsPendingDeactivation(t *testing.T) {
	var posted []func()
	var lib Library
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	a := lib.NewUnixAdapter(&unixActionRecorder{}, 1, func(fn func()) { posted = append(posted, fn) }, func() {}, nil)
	defer a.Close()
	a.registration.epoch.Store(1)
	a.setPublication(1)
	notifyUnixPublication(a.registration.token, false)
	if len(posted) != 1 || a.Publishes() {
		t.Fatal("announcement preflight accepted a stale epoch before the UI drained deactivation")
	}
	a.Announce("stale", false)
	if a.mapper.hasPendingAnnouncement() {
		t.Fatal("stale announcement queued")
	}
	posted[0]()
}

func TestUnixQueuedActions(t *testing.T) {
	var lib Library
	stubCommonProcedures(&lib.common)
	lib.platform.newAdapter = func(_, token, _, _, _, _ uintptr) uintptr { return token }
	lib.platform.updateIfActive = func(_, _, token uintptr) { buildUnixUpdate(token) }
	h := &queuedActionHandler{}
	a := lib.NewUnixAdapter(h, 1, h.post, func() {}, nil)
	defer a.Close()
	a.registration.epoch.Store(1)
	a.setPublication(1)
	testQueuedActions(t, h, &a.mapper, func(root *platform.AXNode) {
		a.SetRoot(root)
		a.Update()
	}, func(request *nativeActionRequest) {
		dispatchUnixAction(&lib, request, a.registration.token)
	})
}
