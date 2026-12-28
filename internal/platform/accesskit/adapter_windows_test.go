//go:build windows && (amd64 || arm64)

package accesskit

import (
	"reflect"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type windowsStubHandler struct {
	platform.Handler
	actions     []string
	values      map[string]string
	text        platform.AccessibleText
	textData    platform.TextState
	selected    [2]int
	replaced    string
	onTextLines func(string)
}

func (h *windowsStubHandler) AXAction(id, action string) {
	h.actions = append(h.actions, id+":"+action)
}

func (h *windowsStubHandler) AXSetValue(id, value string) {
	if h.values == nil {
		h.values = make(map[string]string)
	}
	h.values[id] = value
}

func (h *windowsStubHandler) TextLines(id string) (platform.AccessibleText, bool) {
	if h.onTextLines != nil {
		h.onTextLines(id)
	}
	if h.text.ID == id && id != "" {
		return h.text, true
	}
	return platform.AccessibleText{}, false
}

func (h *windowsStubHandler) AXTextTarget(id string) bool {
	return h.text.ID == id && id != ""
}

func (h *windowsStubHandler) TextState() (platform.TextState, bool) {
	if h.text.ID == "" {
		return platform.TextState{}, false
	}
	return h.textData, true
}

func (h *windowsStubHandler) SelectText(anchor, caret int) {
	h.selected = [2]int{anchor, caret}
}

func (h *windowsStubHandler) ReplaceText(_, _ int, text string) {
	h.replaced = text
}

func newStubWindowsLibrary(
	onUpdate func() uintptr,
	onFocus func(bool) uintptr,
	onRaise func(uintptr),
	onFree func(uintptr),
) (*Library, *int) {
	var lib Library
	var wmGetObjCalls int
	var nextHandle uintptr = 200
	lib.common.nodeNew = func(role) uintptr { return 0x7003 }
	lib.common.addAction = func(uintptr, action) {}
	lib.common.setActiveDescendant = func(uintptr, uint64) {}
	lib.common.setLabelledBy = func(uintptr, uintptr, *uint64) {}
	lib.common.setDescribedBy = func(uintptr, uintptr, *uint64) {}
	lib.common.setRowCount = func(uintptr, uintptr) {}
	lib.common.setRowIndex = func(uintptr, uintptr) {}
	lib.common.setColumnIndex = func(uintptr, uintptr) {}
	lib.common.setColumnCount = func(uintptr, uintptr) {}
	lib.common.setChildren = func(uintptr, uintptr, *uint64) {}
	lib.common.setBounds = func(uintptr, rect) {}
	lib.common.setTransform = func(uintptr, affine) {}
	lib.common.setLabel = func(uintptr, *byte, uintptr) {}
	lib.common.setDescription = func(uintptr, *byte, uintptr) {}
	lib.common.setValue = func(uintptr, *byte, uintptr) {}
	lib.common.setPlaceholder = func(uintptr, *byte, uintptr) {}
	lib.common.setDisabled = func(uintptr) {}
	lib.common.setBusy = func(uintptr) {}
	lib.common.setReadOnly = func(uintptr) {}
	lib.common.setModal = func(uintptr) {}
	lib.common.setRequired = func(uintptr) {}
	lib.common.setInvalid = func(uintptr, invalidKind) {}
	lib.common.setLive = func(uintptr, live) {}
	lib.common.setLiveAtomic = func(uintptr) {}
	lib.common.setOrientation = func(uintptr, orientation) {}
	lib.common.setSortDirection = func(uintptr, sortDirection) {}
	lib.common.setSelected = func(uintptr, bool) {}
	lib.common.setMultiselectable = func(uintptr) {}
	lib.common.setExpanded = func(uintptr, bool) {}
	lib.common.setHasPopup = func(uintptr, popupKind) {}
	lib.common.setToggled = func(uintptr, uint8) {}
	lib.common.setNumeric = func(uintptr, float64) {}
	lib.common.setMinNumeric = func(uintptr, float64) {}
	lib.common.setMaxNumeric = func(uintptr, float64) {}
	lib.common.setLevel = func(uintptr, uintptr) {}
	lib.common.setSizeOfSet = func(uintptr, uintptr) {}
	lib.common.setPosition = func(uintptr, uintptr) {}
	lib.common.setTextSelection = func(uintptr, textSelection) {}
	lib.common.setPreviousOnLine = func(uintptr, uint64) {}
	lib.common.setNextOnLine = func(uintptr, uint64) {}
	lib.common.setCharacterLengths = func(uintptr, uintptr, *uint8) {}
	lib.common.setWordStarts = func(uintptr, uintptr, *uint8) {}
	lib.common.setTextDirection = func(uintptr, uint8) {}
	lib.common.setCharacterPositions = func(uintptr, uintptr, *float32) {}
	lib.common.setCharacterWidths = func(uintptr, uintptr, *float32) {}
	lib.common.treeNew = func(uint64) uintptr { return 0x7002 }
	lib.common.updateNew = func(uintptr, uint64) uintptr { return 0x7001 }
	lib.common.updatePush = func(uintptr, uint64, uintptr) {}
	lib.common.updateSetTree = func(uintptr, uintptr) {}
	lib.common.actionRequestFree = func(*nativeActionRequest) {}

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
		_ = buildWindowsUpdate(token)
		if onUpdate != nil {
			return onUpdate()
		}
		return 0
	}
	lib.platform.updateFocus = func(_ uintptr, focused bool) uintptr {
		if onFocus != nil {
			return onFocus(focused)
		}
		return 0
	}
	lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
		wmGetObjCalls++
		_ = activateWindowsUpdate(token)
		return optLResult{hasValue: true, value: 0x4242}
	}
	lib.platform.raiseEvents = func(ev uintptr) {
		if onRaise != nil {
			onRaise(ev)
		}
	}
	return &lib, &wmGetObjCalls
}

func TestWindowsCallbackSignaturesReturnUintptr(t *testing.T) {
	// Windows purego.NewCallback delegates to syscall.NewCallback, which panics
	// if any callback does not return exactly one uintptr-sized value.
	fns := map[string]any{
		"activateWindowsUpdate": activateWindowsUpdate,
		"buildWindowsUpdate":    buildWindowsUpdate,
		"actionClosure": func(request *nativeActionRequest, token uintptr) uintptr {
			return dispatchWindowsAction(nil, request, token)
		},
	}
	for name, fn := range fns {
		ty := reflect.TypeOf(fn)
		if ty.NumOut() != 1 || ty.Out(0).Kind() != reflect.Uintptr {
			t.Errorf("%s has %d return values (out0=%v), want exactly 1 uintptr", name, ty.NumOut(), ty.Out(0))
		}
	}
	// Verify optLResult layout matches C struct accesskit_opt_lresult (16 bytes on 64-bit Windows).
	var opt optLResult
	if got := unsafe.Sizeof(opt); got != 16 {
		t.Fatalf("sizeof(optLResult) = %d, want 16", got)
	}
	if got := unsafe.Offsetof(opt.value); got != 8 {
		t.Fatalf("offsetof(optLResult.value) = %d, want 8", got)
	}
}

func TestWindowsAdapterOnDemandLifecycle(t *testing.T) {
	var events []string
	var raised []uintptr
	var freed []uintptr
	lib, wmCalls := newStubWindowsLibrary(
		func() uintptr {
			events = append(events, "updateIfActive")
			return 0x9001
		},
		func(focused bool) uintptr {
			if focused {
				events = append(events, "focus:true")
			} else {
				events = append(events, "focus:false")
			}
			return 0x9002
		},
		func(ev uintptr) { raised = append(raised, ev) },
		func(h uintptr) { freed = append(freed, h) },
	)

	var activateCalls int
	var a *WindowsAdapter
	root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
	a = lib.NewWindowsAdapter(0x1234, false, 1.5, WindowsAdapterOptions{}, &windowsStubHandler{}, func(fn func()) { fn() }, func() {
		activateCalls++
		events = append(events, "onActivate")
		a.SetRoot(root)
	})

	if a.Publishes() || a.HasRoot() {
		t.Fatalf("new adapter publishes=%v hasRoot=%v, want false/false", a.Publishes(), a.HasRoot())
	}

	// Inactive Update must be a zero-cost no-op.
	a.SetFocused(true)
	a.Update()
	if a.Publishes() || activateCalls != 0 || len(events) != 0 || len(raised) != 0 {
		t.Fatalf("inactive Update invoked native hooks: publishes=%v activate=%d events=%v raised=%v",
			a.Publishes(), activateCalls, events, raised)
	}

	// Non-client MSAA object ID (e.g. OBJID_SYSMENU = -1, OBJID_TITLEBAR = -2) must not activate.
	if _, ok := a.HandleWMGetObject(0, ^uintptr(0)); ok || a.Publishes() || *wmCalls != 0 {
		t.Fatalf("OBJID_SYSMENU unexpectedly handled: ok=%v publishes=%v wmCalls=%d", ok, a.Publishes(), *wmCalls)
	}
	if _, ok := a.HandleWMGetObject(0, uintptr(uint32(0xfffffffe))); ok || a.Publishes() || *wmCalls != 0 {
		t.Fatalf("OBJID_TITLEBAR unexpectedly handled: ok=%v publishes=%v wmCalls=%d", ok, a.Publishes(), *wmCalls)
	}

	// First UiaRootObjectId (-25, sign-extended to 64-bit) syncs staged focus into State::Inactive and activates.
	uiaRootLParam := ^uintptr(24) // int64(-25) as uintptr
	lres, ok := a.HandleWMGetObject(0, uiaRootLParam)
	if !ok || lres != 0x4242 {
		t.Fatalf("HandleWMGetObject(UiaRootObjectId) = (%#x, %v), want (0x4242, true)", lres, ok)
	}
	if !a.Publishes() || activateCalls != 1 || *wmCalls != 1 || a.dirty {
		t.Fatalf("post-activation state: publishes=%v activate=%d wmCalls=%d dirty=%v",
			a.Publishes(), activateCalls, *wmCalls, a.dirty)
	}
	if len(events) != 2 || events[0] != "focus:true" || events[1] != "onActivate" {
		t.Fatalf("activation sequence = %v, want [focus:true onActivate]", events)
	}

	// Subsequent WM_GETOBJECT (32-bit zero-extended OBJID_CLIENT = 0xfffffffc) must not re-run onActivate.
	objIDClientLParam := uintptr(uint32(0xfffffffc))
	if _, ok := a.HandleWMGetObject(0, objIDClientLParam); !ok || activateCalls != 1 || *wmCalls != 2 {
		t.Fatalf("second WM_GETOBJECT: ok=%v activate=%d wmCalls=%d", ok, activateCalls, *wmCalls)
	}

	// Active Update pushes dirty changes and focus transitions in order (blur before update, focus after).
	events, raised = nil, nil
	a.SetScale(2.0)
	a.SetFocused(false)
	a.Update()
	if len(events) != 2 || events[0] != "focus:false" || events[1] != "updateIfActive" {
		t.Fatalf("blur+update order = %v, want [focus:false updateIfActive]", events)
	}
	if len(raised) != 2 || raised[0] != 0x9002 || raised[1] != 0x9001 {
		t.Fatalf("raised events = %v, want [0x9002 0x9001]", raised)
	}

	events, raised = nil, nil
	a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Updated", Checked: -1})
	a.SetFocused(true)
	a.Update()
	if len(events) != 2 || events[0] != "updateIfActive" || events[1] != "focus:true" {
		t.Fatalf("update+focus order = %v, want [updateIfActive focus:true]", events)
	}

	token := a.registration.token
	handle := a.handle
	a.Close()
	if a.Publishes() || a.HasRoot() || len(freed) != 1 || freed[0] != handle {
		t.Fatalf("Close state: publishes=%v hasRoot=%v freed=%v", a.Publishes(), a.HasRoot(), freed)
	}
	// Idempotent Close and post-close no-ops.
	a.Close()
	a.Update()
	if _, ok := a.HandleWMGetObject(0, uiaRootLParam); ok || activateWindowsUpdate(token) != 0 {
		t.Fatal("closed adapter processed WM_GETOBJECT or callback")
	}
}

func TestWindowsAdapterRefuseNonClientOptionalProbes(t *testing.T) {
	t.Run("fallback-0.23.2", func(t *testing.T) {
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		if lib.SupportsRefuseNonClientSupport() {
			t.Fatal("0.23.2 stub unexpectedly reported RefuseNonClientSupport")
		}
		a := lib.NewWindowsAdapter(0x1, false, 1, WindowsAdapterOptions{RefuseNonClientSupport: true}, &windowsStubHandler{}, func(func()) {}, nil)
		defer a.Close()
		if a.handle == 0 || a.RefuseNonClientSupportActive() {
			t.Fatalf("fallback creation: handle=%#x refuse=%v", a.handle, a.RefuseNonClientSupportActive())
		}
	})

	t.Run("setter-hook", func(t *testing.T) {
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		var calledHandle uintptr
		var calledRefuse bool
		lib.platform.setRefuseNonClientSupport = func(adapter uintptr, refuse bool) {
			calledHandle, calledRefuse = adapter, refuse
		}
		if !lib.SupportsRefuseNonClientSupport() {
			t.Fatal("setter hook not detected")
		}
		a := lib.NewWindowsAdapter(0x2, false, 1, WindowsAdapterOptions{RefuseNonClientSupport: true}, &windowsStubHandler{}, func(func()) {}, nil)
		defer a.Close()
		if !a.RefuseNonClientSupportActive() || calledHandle != a.handle || !calledRefuse {
			t.Fatalf("setter hook state: active=%v handle=%#x/%#x refuse=%v",
				a.RefuseNonClientSupportActive(), calledHandle, a.handle, calledRefuse)
		}
		// Standard window must not enable refuse.
		calledHandle, calledRefuse = 0, false
		std := lib.NewWindowsAdapter(0x3, false, 1, WindowsAdapterOptions{RefuseNonClientSupport: false}, &windowsStubHandler{}, func(func()) {}, nil)
		defer std.Close()
		if std.RefuseNonClientSupportActive() || calledHandle != 0 {
			t.Fatalf("standard window enabled refuse: active=%v handle=%#x", std.RefuseNonClientSupportActive(), calledHandle)
		}
	})

	t.Run("new-with-options-hook", func(t *testing.T) {
		lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
		var gotOpts uint32
		lib.platform.newAdapterWithOptions = func(_ uintptr, _ bool, opts uint32, _, _ uintptr) uintptr {
			gotOpts = opts
			return 0x5555
		}
		if !lib.SupportsRefuseNonClientSupport() {
			t.Fatal("newAdapterWithOptions hook not detected")
		}
		a := lib.NewWindowsAdapter(0x4, false, 1, WindowsAdapterOptions{RefuseNonClientSupport: true}, &windowsStubHandler{}, func(func()) {}, nil)
		defer a.Close()
		if a.handle != 0x5555 || !a.RefuseNonClientSupportActive() || gotOpts != windowsAdapterOptionRefuseNonClientSupport {
			t.Fatalf("with-options state: handle=%#x active=%v opts=%#x", a.handle, a.RefuseNonClientSupportActive(), gotOpts)
		}
	})
}

func TestWindowsAdapterActionDispatchAndPostCloseSafety(t *testing.T) {
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	var freedRequests int
	lib.common.actionRequestFree = func(*nativeActionRequest) { freedRequests++ }

	h := &windowsStubHandler{}
	var posted []func()
	a := lib.NewWindowsAdapter(0x7, true, 1, WindowsAdapterOptions{}, h, func(fn func()) {
		posted = append(posted, fn)
	}, nil)

	root := &platform.AXNode{
		ID: "win", Role: "window", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "Go", Actions: []string{"press"}, Checked: -1},
			{ID: "slider", Role: "slider", Label: "Vol", Value: "50", Actions: []string{"set_value"}, Checked: -1},
		},
	}
	a.SetRoot(root)
	_, _ = a.HandleWMGetObject(0, ^uintptr(24))

	btnID := a.mapper.byKey[nodeKey{id: "btn"}].node.id
	sliderID := a.mapper.byKey[nodeKey{id: "slider"}].node.id
	token := a.registration.token

	clickReq := nativeActionRequest{action: actionClick, target: btnID}
	if got := dispatchWindowsAction(lib, &clickReq, token); got != 0 {
		t.Fatalf("dispatchWindowsAction returned %d, want 0", got)
	}
	valReq := nativeActionRequest{
		action: actionSetValue,
		target: sliderID,
		data: nativeOptionalActionData{
			hasValue: true,
			value:    nativeActionData{tag: actionDataNumericValue, payload: [4]uint64{0x4052c00000000000}}, // 75.0
		},
	}
	_ = dispatchWindowsAction(lib, &valReq, token)

	if freedRequests != 2 || len(posted) != 2 {
		t.Fatalf("freed=%d posted=%d, want 2/2", freedRequests, len(posted))
	}
	for _, fn := range posted {
		fn()
	}
	posted = nil
	if len(h.actions) != 1 || h.actions[0] != "btn:press" || h.values["slider"] != "75" {
		t.Fatalf("handler actions=%v values=%v, want [btn:press] slider=75", h.actions, h.values)
	}

	// Queue one action, close the adapter before the UI thread drains it, and also
	// send a late callback after Close: neither may reach handler, and all requests
	// must still be freed.
	_ = dispatchWindowsAction(lib, &clickReq, token)
	a.Close()
	_ = dispatchWindowsAction(lib, &clickReq, token)
	for _, fn := range posted {
		fn()
	}
	if freedRequests != 4 || len(h.actions) != 1 {
		t.Fatalf("post-close safety failed: freed=%d actions=%v", freedRequests, h.actions)
	}
}

func TestWindowsAdapterRaiseReentrancyGuard(t *testing.T) {
	var updateCalls, focusCalls int
	var a *WindowsAdapter
	reentered := false
	root1 := &platform.AXNode{ID: "win", Role: "window", Label: "First", Checked: -1}
	root2 := &platform.AXNode{ID: "win", Role: "window", Label: "Second", Checked: -1}

	lib, _ := newStubWindowsLibrary(
		func() uintptr {
			updateCalls++
			return 0x9100 + uintptr(updateCalls)
		},
		func(bool) uintptr {
			focusCalls++
			return 0x9200 + uintptr(focusCalls)
		},
		func(uintptr) {
			if reentered {
				return
			}
			reentered = true
			// Simulate a COM STA message pump reentering during UiaRaiseAutomationEvent.
			a.SetRoot(root2)
			a.SetFocused(false)
			a.Update()
			if updateCalls != 1 || focusCalls != 0 {
				t.Errorf("nested Update ran during raise: updateCalls=%d focusCalls=%d", updateCalls, focusCalls)
			}
		},
		nil,
	)

	a = lib.NewWindowsAdapter(0x9, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {
		a.SetRoot(root1)
	})
	defer a.Close()

	if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || !a.Publishes() {
		t.Fatal("failed to activate adapter")
	}

	// Trigger outer Update which raises and triggers STA reentrancy.
	a.SetRoot(root1)
	a.Update()
	if !reentered {
		t.Fatal("reentrancy hook did not run")
	}
	if updateCalls != 1 || focusCalls != 0 {
		t.Fatalf("outer Update ran nested updates: updateCalls=%d focusCalls=%d, want 1/0", updateCalls, focusCalls)
	}
	if !a.Pending() {
		t.Fatal("expected Pending() == true after reentrant SetRoot/SetFocused during raise")
	}

	// Subsequent top-level Update drains the deferred blur and second root.
	a.Update()
	if updateCalls != 2 || focusCalls != 1 || a.Pending() {
		t.Fatalf("post-reentry Update state: updateCalls=%d focusCalls=%d pending=%v", updateCalls, focusCalls, a.Pending())
	}
}

func TestWindowsAdapterPendingMatchesUpdatePredicate(t *testing.T) {
	var updateCalls int
	lib, _ := newStubWindowsLibrary(
		func() uintptr {
			updateCalls++
			return 0
		},
		nil,
		nil,
		nil,
	)

	// Placeholder activation (onActivate leaves root == nil) followed by SetScale:
	// dirty is true while root is nil, so Update cannot consume it and Pending
	// must report false to avoid spinning wmAmbiAX.
	a := lib.NewWindowsAdapter(0x11, false, 1.0, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
	defer a.Close()

	if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || !a.Publishes() {
		t.Fatal("failed to enter Placeholder active state")
	}
	a.SetScale(2.0)
	if a.Pending() {
		t.Fatal("Placeholder with nil root and dirty scale reported Pending() == true")
	}
	a.Update()
	if updateCalls != 0 || a.Pending() {
		t.Fatalf("Placeholder Update state: updateCalls=%d pending=%v, want 0/false", updateCalls, a.Pending())
	}

	// Staging a real root flips Pending to true; Update consumes it with scale=2.0.
	root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
	a.SetRoot(root)
	if !a.Pending() {
		t.Fatal("expected Pending() == true after staging non-nil root")
	}
	a.Update()
	if updateCalls != 1 || a.Pending() || a.publishedScale != 2.0 {
		t.Fatalf("post-root Update state: updateCalls=%d pending=%v publishedScale=%v", updateCalls, a.Pending(), a.publishedScale)
	}

	// Clearing root via SetRoot(nil) on an active adapter must not spin either.
	a.SetRoot(nil)
	if a.Pending() {
		t.Fatal("active adapter with SetRoot(nil) reported Pending() == true")
	}
	a.Update()
	if updateCalls != 1 || a.Pending() {
		t.Fatalf("post-nil-root Update state: updateCalls=%d pending=%v, want 1/false", updateCalls, a.Pending())
	}

	// Reentrant building / inNative / raising states suppress Pending() until Update() returns.
	t.Run("building-inNative-raising-suppress-Pending", func(t *testing.T) {
		var a2 *WindowsAdapter
		var calls int
		var buildingPending, nativePending, raisingPending bool
		var nestedBuild, nestedNative, nestedRaise int
		var hookBuild, hookNative, hookRaise bool

		h := &windowsStubHandler{
			text: platform.AccessibleText{
				ID:   "notes",
				Text: "abc",
				Lines: []platform.TextLine{
					{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
				},
			},
		}
		h.onTextLines = func(string) {
			if hookBuild {
				hookBuild = false
				a2.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "FromBuild", Checked: -1})
				a2.SetFocused(true)
				buildingPending = a2.Pending()
				before := calls
				a2.Update()
				nestedBuild = calls - before
			}
		}

		lib2, _ := newStubWindowsLibrary(
			func() uintptr {
				calls++
				if hookNative {
					hookNative = false
					a2.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "FromNative", Checked: -1})
					nativePending = a2.Pending()
					before := calls
					a2.Update()
					nestedNative = calls - before
				}
				if hookRaise {
					return 0x9901
				}
				return 0
			},
			nil,
			func(uintptr) {
				if hookRaise {
					hookRaise = false
					a2.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "FromRaise", Checked: -1})
					a2.SetFocused(false)
					raisingPending = a2.Pending()
					before := calls
					a2.Update()
					nestedRaise = calls - before
				}
			},
			nil,
		)

		a2 = lib2.NewWindowsAdapter(0x12, false, 1.0, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
		defer a2.Close()
		if _, ok := a2.HandleWMGetObject(0, ^uintptr(24)); !ok || !a2.Publishes() {
			t.Fatal("failed to enter Placeholder active state")
		}

		hookBuild = true
		a2.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "OuterBuild", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
			},
		})
		a2.Update()
		if buildingPending || nestedBuild != 0 || !a2.Pending() {
			t.Fatalf("building guard mismatch: buildingPending=%v nested=%d postPending=%v",
				buildingPending, nestedBuild, a2.Pending())
		}
		a2.Update()
		if a2.Pending() {
			t.Fatal("follow-up Update did not clear building-staged work")
		}

		hookNative = true
		a2.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "OuterNative", Checked: -1})
		a2.Update()
		if nativePending || nestedNative != 0 || !a2.Pending() {
			t.Fatalf("inNative guard mismatch: nativePending=%v nested=%d postPending=%v",
				nativePending, nestedNative, a2.Pending())
		}
		a2.Update()
		if a2.Pending() {
			t.Fatal("follow-up Update did not clear inNative-staged work")
		}

		hookRaise = true
		a2.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "OuterRaise", Checked: -1})
		a2.Update()
		if raisingPending || nestedRaise != 0 || !a2.Pending() {
			t.Fatalf("raising guard mismatch: raisingPending=%v nested=%d postPending=%v",
				raisingPending, nestedRaise, a2.Pending())
		}
		a2.Update()
		if a2.Pending() {
			t.Fatal("follow-up Update did not clear raising-staged work")
		}
	})
}

func TestWindowsAdapterCloseDuringNativeCallbackDefersFree(t *testing.T) {
	t.Run("onActivate-close", func(t *testing.T) {
		var freed []uintptr
		var actResult uintptr = 0xdead
		var freedMidNative int
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(nil, nil, nil, func(h uintptr) {
			freed = append(freed, h)
		})
		lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
			actResult = activateWindowsUpdate(token)
			freedMidNative = len(freed)
			return optLResult{hasValue: true, value: 0x4242}
		}

		a = lib.NewWindowsAdapter(0x21, false, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {
			// Window closes reentrantly inside onActivate (e.g. from Handler/Frame).
			a.Close()
			// Second Close while still inNative must remain idempotent.
			a.Close()
		})
		origHandle := a.handle

		lres, ok := a.HandleWMGetObject(0, ^uintptr(24))
		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called while handleWMGetObj was still on stack: freedMidNative=%d", freedMidNative)
		}
		if actResult != 0 {
			t.Fatalf("activateWindowsUpdate returned %#x after reentrant Close, want 0", actResult)
		}
		if ok || lres != 0 {
			t.Fatalf("HandleWMGetObject returned (%#x, %v) after reentrant Close, want (0, false)", lres, ok)
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
		}
		a.Close()
		if len(freed) != 1 {
			t.Fatalf("post-unwind Close freed twice: freed=%v", freed)
		}
	})

	t.Run("textLines-close", func(t *testing.T) {
		var freed []uintptr
		var raised []uintptr
		var updateCalls int
		var updateNewCalls int
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(
			nil,
			nil,
			func(ev uintptr) { raised = append(raised, ev) },
			func(h uintptr) { freed = append(freed, h) },
		)
		lib.common.updateNew = func(uintptr, uint64) uintptr {
			updateNewCalls++
			return 0x7001
		}
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			updateCalls++
			return 0x9999
		}

		h := &windowsStubHandler{
			text: platform.AccessibleText{
				ID:   "notes",
				Text: "abc",
				Lines: []platform.TextLine{
					{
						ID:         1,
						Start:      0,
						End:        3,
						Width:      24,
						Height:     14,
						Clusters:   []int{1, 1, 1},
						WordStarts: []int{0},
					},
				},
			},
		}
		h.onTextLines = func(string) {
			a.Close()
		}
		a = lib.NewWindowsAdapter(0x22, true, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
		origHandle := a.handle
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || !a.Publishes() {
			t.Fatal("failed to activate adapter")
		}

		root := &platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
			},
		}
		a.SetRoot(root)
		a.Update()

		if updateCalls != 0 {
			t.Fatalf("updateIfActive called %d times after Close inside TextLines, want 0", updateCalls)
		}
		if updateNewCalls != 0 {
			t.Fatalf("native tree update allocated %d times after Close inside TextLines, want 0", updateNewCalls)
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("free mismatch after TextLines Close: freed=%v, want [%#x]", freed, origHandle)
		}
		if len(raised) != 0 {
			t.Fatalf("raised events %v after adapter closed inside TextLines, want none", raised)
		}
		if a.Invalidate() {
			t.Fatal("closed adapter retained stale mapper editor state (Invalidate() == true)")
		}
		a.Close()
		if len(freed) != 1 {
			t.Fatalf("duplicate Close freed twice: freed=%v", freed)
		}
	})

	t.Run("native-update-close", func(t *testing.T) {
		var freed []uintptr
		var raised []uintptr
		var freedMidNative int
		var factoryResult uintptr
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(
			nil,
			nil,
			func(ev uintptr) { raised = append(raised, ev) },
			func(h uintptr) { freed = append(freed, h) },
		)
		lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
			factoryResult = buildWindowsUpdate(token)
			a.Close()
			a.Close()
			freedMidNative = len(freed)
			return 0x9999
		}

		a = lib.NewWindowsAdapter(0x23, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
		origHandle := a.handle
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || !a.Publishes() {
			t.Fatal("failed to activate adapter")
		}

		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Checked: -1})
		a.Update()

		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called while updateIfActive was still on stack: freedMidNative=%d", freedMidNative)
		}
		if factoryResult == 0 {
			t.Fatal("buildWindowsUpdate returned null staged update during native-update-close")
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
		}
		if len(raised) != 1 || raised[0] != 0x9999 {
			t.Fatalf("raised events = %#x, want [0x9999] (must consume non-null queued events once)", raised)
		}
		if a.Invalidate() {
			t.Fatal("closed adapter retained stale mapper editor state (Invalidate() == true)")
		}
	})

	t.Run("native-focus-close", func(t *testing.T) {
		var freed []uintptr
		var raised []uintptr
		var freedMidNative int
		var a *WindowsAdapter

		var updateFocusCalls int
		lib, _ := newStubWindowsLibrary(
			nil,
			nil,
			func(ev uintptr) { raised = append(raised, ev) },
			func(h uintptr) { freed = append(freed, h) },
		)
		lib.platform.updateFocus = func(_ uintptr, _ bool) uintptr {
			updateFocusCalls++
			a.Close()
			freedMidNative = len(freed)
			return 0x8888
		}

		a = lib.NewWindowsAdapter(0x24, false, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
		origHandle := a.handle
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || !a.Publishes() {
			t.Fatal("failed to activate adapter")
		}

		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Checked: -1})
		a.Update()
		a.SetFocused(true)
		a.Update()

		if updateFocusCalls != 1 {
			t.Fatalf("updateFocus calls = %d, want 1", updateFocusCalls)
		}
		if freedMidNative != 0 {
			t.Fatalf("freeAdapter called while updateFocus was still on stack: freedMidNative=%d", freedMidNative)
		}
		if len(freed) != 1 || freed[0] != origHandle {
			t.Fatalf("deferred free mismatch: freed=%v, want [%#x]", freed, origHandle)
		}
		if len(raised) != 1 || raised[0] != 0x8888 {
			t.Fatalf("raised events = %#x, want [0x8888]", raised)
		}
	})
}

func TestWindowsAdapterNativeBorrowReentrancyGuard(t *testing.T) {
	t.Run("onActivate-reentry", func(t *testing.T) {
		var handleCalls, updateCalls, focusCalls int
		var nestedWMResult uintptr
		var nestedWMOK bool
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(
			func() uintptr {
				updateCalls++
				return 0
			},
			func(bool) uintptr {
				focusCalls++
				return 0
			},
			nil,
			nil,
		)
		lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
			handleCalls++
			_ = activateWindowsUpdate(token)
			return optLResult{hasValue: true, value: 0x4242}
		}

		root := &platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1}
		a = lib.NewWindowsAdapter(0x31, false, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {
			a.SetRoot(root)
			a.SetFocused(true)
			// Reenter while handleWMGetObj holds an active &mut Adapter borrow.
			nestedWMResult, nestedWMOK = a.HandleWMGetObject(0, ^uintptr(24))
			a.Update()
			if handleCalls != 1 || updateCalls != 0 || focusCalls != 0 {
				t.Errorf("reentrant calls entered native adapter during onActivate: handle=%d update=%d focus=%d",
					handleCalls, updateCalls, focusCalls)
			}
		})
		defer a.Close()

		lres, ok := a.HandleWMGetObject(0, ^uintptr(24))
		if !ok || lres != 0x4242 {
			t.Fatalf("outer HandleWMGetObject = (%#x, %v), want (0x4242, true)", lres, ok)
		}
		if nestedWMOK || nestedWMResult != 0 {
			t.Fatalf("nested HandleWMGetObject during onActivate = (%#x, %v), want (0, false)", nestedWMResult, nestedWMOK)
		}
		if handleCalls != 1 || updateCalls != 0 || focusCalls != 0 {
			t.Fatalf("post-activation native counts: handle=%d update=%d focus=%d, want 1/0/0",
				handleCalls, updateCalls, focusCalls)
		}
		if !a.Publishes() || !a.Pending() {
			t.Fatalf("expected active adapter with pending deferred focus: publishes=%v pending=%v", a.Publishes(), a.Pending())
		}

		// Subsequent HandleWMGetObject and top-level Update resume normal operation.
		if lres, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || lres != 0x4242 || handleCalls != 2 {
			t.Fatalf("post-activation HandleWMGetObject = (%#x, %v) calls=%d", lres, ok, handleCalls)
		}
		a.Update()
		if focusCalls != 1 || a.Pending() {
			t.Fatalf("post-activation Update did not drain deferred focus: focusCalls=%d pending=%v", focusCalls, a.Pending())
		}
	})

	t.Run("textLines-reentry", func(t *testing.T) {
		var handleCalls, updateCalls, focusCalls int
		var nestedWMOK bool
		var reentered bool
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(
			func() uintptr {
				updateCalls++
				return 0
			},
			func(bool) uintptr {
				focusCalls++
				return 0
			},
			nil,
			nil,
		)
		lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
			handleCalls++
			_ = activateWindowsUpdate(token)
			return optLResult{hasValue: true, value: 0x4242}
		}

		h := &windowsStubHandler{
			text: platform.AccessibleText{
				ID:   "notes",
				Text: "abc",
				Lines: []platform.TextLine{
					{ID: 1, Start: 0, End: 3, Width: 24, Height: 14, Clusters: []int{1, 1, 1}, WordStarts: []int{0}},
				},
			},
		}
		h.onTextLines = func(string) {
			if reentered {
				return
			}
			reentered = true
			a.SetFocused(false)
			_, nestedWMOK = a.HandleWMGetObject(0, ^uintptr(24))
			a.Update()
			if handleCalls != 1 || updateCalls != 0 || focusCalls != 0 {
				t.Errorf("reentrant calls entered native adapter during TextLines: handle=%d update=%d focus=%d",
					handleCalls, updateCalls, focusCalls)
			}
		}

		a = lib.NewWindowsAdapter(0x32, true, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
		defer a.Close()
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || handleCalls != 1 {
			t.Fatal("failed to activate adapter")
		}

		root := &platform.AXNode{
			ID: "win", Role: "window", Checked: -1,
			Children: []*platform.AXNode{
				{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true},
			},
		}
		a.SetRoot(root)
		a.Update()
		if !reentered {
			t.Fatal("TextLines reentrancy hook did not run")
		}
		if nestedWMOK {
			t.Fatal("nested HandleWMGetObject during TextLines unexpectedly succeeded")
		}
		if handleCalls != 1 || updateCalls != 1 || focusCalls != 0 {
			t.Fatalf("post-TextLines counts: handle=%d update=%d focus=%d, want 1/1/0",
				handleCalls, updateCalls, focusCalls)
		}
		if !a.Pending() {
			t.Fatal("expected Pending() == true for focus staged during TextLines")
		}
		a.Update()
		if focusCalls != 1 || a.Pending() {
			t.Fatalf("follow-up Update did not flush focus: focusCalls=%d pending=%v", focusCalls, a.Pending())
		}
	})

	t.Run("raising-allows-wmgetobject", func(t *testing.T) {
		var handleCalls int
		var wmDuringRaiseOK bool
		var wmDuringRaiseRes uintptr
		var a *WindowsAdapter

		lib, _ := newStubWindowsLibrary(
			func() uintptr { return 0x9501 },
			nil,
			func(uintptr) {
				// During raise, inNative is 0 so HandleWMGetObject must still succeed.
				wmDuringRaiseRes, wmDuringRaiseOK = a.HandleWMGetObject(0, ^uintptr(24))
			},
			nil,
		)
		lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
			handleCalls++
			_ = activateWindowsUpdate(token)
			return optLResult{hasValue: true, value: 0x4242}
		}

		a = lib.NewWindowsAdapter(0x33, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
		defer a.Close()
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok {
			t.Fatal("failed to activate adapter")
		}
		a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Main", Checked: -1})
		a.Update()
		if !wmDuringRaiseOK || wmDuringRaiseRes != 0x4242 || handleCalls != 2 {
			t.Fatalf("HandleWMGetObject during raise = (%#x, %v) calls=%d, want (0x4242, true) calls=2",
				wmDuringRaiseRes, wmDuringRaiseOK, handleCalls)
		}
	})
}

func TestWindowsRealLibraryAdapterLifecycle(t *testing.T) {
	lib := requireTestLibrary(t)
	// Calling NewWindowsAdapter on a null HWND is not safe for real Win32
	// WM_GETOBJECT, so verify callback registration, optional probe status,
	// and real native Update/Close with a synthetic handle-free adapter only
	// when a real HWND is not required: here we verify the library bound all
	// required symbols and created valid Windows callbacks without panicking.
	if lib.platform.newAdapter == nil || lib.platform.freeAdapter == nil ||
		lib.platform.updateIfActive == nil || lib.platform.updateFocus == nil ||
		lib.platform.handleWMGetObj == nil || lib.platform.raiseEvents == nil {
		t.Fatal("real accesskit.dll did not bind all required Windows adapter symbols")
	}
	cbs := lib.ensureWindowsCallbacks()
	if cbs.activation == 0 || cbs.factory == 0 || cbs.action == 0 {
		t.Fatalf("Windows callbacks were not created: %+v", cbs)
	}
	t.Logf("accesskit.dll loaded; SupportsRefuseNonClientSupport=%v", lib.SupportsRefuseNonClientSupport())
}

func TestStubWindowsLibraryCoversAllProcedures(t *testing.T) {
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	for _, b := range lib.common.table() {
		v := reflect.ValueOf(b.fn).Elem()
		if v.IsNil() {
			t.Errorf("newStubWindowsLibrary left common symbol %q nil", b.name)
		}
	}
	vCommon := reflect.ValueOf(lib.common)
	tCommon := vCommon.Type()
	for i := range tCommon.NumField() {
		f := vCommon.Field(i)
		if f.Kind() == reflect.Func && f.IsNil() {
			t.Errorf("newStubWindowsLibrary left procedures.%s nil", tCommon.Field(i).Name)
		}
	}
	for _, b := range lib.platform.table() {
		v := reflect.ValueOf(b.fn).Elem()
		if v.IsNil() {
			t.Errorf("newStubWindowsLibrary left platform symbol %q nil", b.name)
		}
	}
}

func TestWindowsAdapterLabelPublishesValue(t *testing.T) {
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	var nextNode uintptr = 0x8000
	nodeRoles := map[uintptr]role{}
	nodeLabels := map[uintptr]string{}
	nodeValues := map[uintptr]string{}
	var labelHandles []uintptr

	lib.common.nodeNew = func(r role) uintptr {
		nextNode++
		nodeRoles[nextNode] = r
		if r == roleLabel {
			labelHandles = append(labelHandles, nextNode)
		}
		return nextNode
	}
	lib.common.setLabel = func(h uintptr, ptr *byte, n uintptr) {
		nodeLabels[h] = string(unsafe.Slice(ptr, int(n)))
	}
	lib.common.setValue = func(h uintptr, ptr *byte, n uintptr) {
		nodeValues[h] = string(unsafe.Slice(ptr, int(n)))
	}

	a := lib.NewWindowsAdapter(0x41, true, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
	defer a.Close()

	a.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "Main", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "status", Role: "statictext", Label: "Clicks: 0", Checked: -1},
		},
	})
	if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok {
		t.Fatal("failed to activate adapter")
	}
	if len(labelHandles) != 1 {
		t.Fatalf("initial roleLabel node count = %d, want 1", len(labelHandles))
	}
	h0 := labelHandles[0]
	if nodeLabels[h0] != "Clicks: 0" || nodeValues[h0] != "Clicks: 0" {
		t.Fatalf("initial roleLabel native (label=%q value=%q), want both %q", nodeLabels[h0], nodeValues[h0], "Clicks: 0")
	}

	a.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "Main", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "status", Role: "statictext", Label: "Clicks: 1", Checked: -1},
		},
	})
	a.Update()
	if len(labelHandles) != 2 {
		t.Fatalf("updated roleLabel node count = %d, want 2", len(labelHandles))
	}
	h1 := labelHandles[1]
	if nodeLabels[h1] != "Clicks: 1" || nodeValues[h1] != "Clicks: 1" {
		t.Fatalf("updated roleLabel native (label=%q value=%q), want both %q", nodeLabels[h1], nodeValues[h1], "Clicks: 1")
	}
}

type triStateWinBuilt struct {
	rootID uint64
	labels []string
	scale  float64
}

type triStateWinStub struct {
	lib         *Library
	state       string // "inactive", "placeholder", "active"
	built       []triStateWinBuilt
	wmCalls     int
	updateCalls int
	t           *testing.T
}

func newTriStateWindowsStub(t *testing.T) *triStateWinStub {
	t.Helper()
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	s := &triStateWinStub{lib: lib, state: "inactive", t: t}
	nextNode := uintptr(0x8800)
	var curLabels []string
	var curScale float64
	var curRoot uint64
	lib.common.nodeNew = func(role) uintptr {
		nextNode++
		return nextNode
	}
	lib.common.setLabel = func(_ uintptr, ptr *byte, n uintptr) {
		curLabels = append(curLabels, string(unsafe.Slice(ptr, int(n))))
	}
	lib.common.setTransform = func(_ uintptr, tr affine) {
		curScale = tr.scaleX
	}
	lib.common.updateNew = func(uintptr, uint64) uintptr {
		curLabels = nil
		curScale = 1
		curRoot = 0
		return 0x7101
	}
	lib.common.treeNew = func(root uint64) uintptr {
		curRoot = root
		return 0x7102
	}
	lib.common.updateSetTree = func(_, _ uintptr) {}
	lib.common.updatePush = func(uintptr, uint64, uintptr) {}

	record := func() {
		s.built = append(s.built, triStateWinBuilt{
			rootID: curRoot,
			labels: append([]string(nil), curLabels...),
			scale:  curScale,
		})
	}
	lib.platform.handleWMGetObj = func(_, _, _, _, token uintptr) optLResult {
		s.wmCalls++
		if s.state == "inactive" {
			if u := activateWindowsUpdate(token); u != 0 {
				if curRoot == 0 {
					t.Errorf("activateWindowsUpdate promoted Active with root=0")
				}
				s.state = "active"
				record()
			} else {
				s.state = "placeholder"
			}
		}
		return optLResult{hasValue: true, value: 0x4242}
	}
	lib.platform.updateIfActive = func(_, _, token uintptr) uintptr {
		s.updateCalls++
		if s.state == "inactive" {
			return 0
		}
		if buildWindowsUpdate(token) != 0 {
			if s.state == "placeholder" {
				if curRoot == 0 {
					t.Errorf("Placeholder update_if_active promoted without root=rootID")
				} else {
					s.state = "active"
				}
			}
			record()
		}
		return 0x9001
	}
	return s
}

func TestWindowsAdapterPlaceholderPromotionAndReentrancy(t *testing.T) {
	t.Run("placeholder-first-Update-promotes-active-without-second-WM_GETOBJECT", func(t *testing.T) {
		s := newTriStateWindowsStub(t)
		a := s.lib.NewWindowsAdapter(0x55, false, 1, WindowsAdapterOptions{}, &windowsStubHandler{}, func(func()) {}, func() {})
		defer a.Close()

		// Initial WM_GETOBJECT while root == nil moves Rust Inactive -> Placeholder.
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok {
			t.Fatal("initial HandleWMGetObject failed")
		}
		if s.state != "placeholder" || !a.Publishes() || !a.nativeReady || a.Pending() || len(s.built) != 0 || a.publishedScale != 0 {
			t.Fatalf("Placeholder state mismatch: state=%s publishes=%v nativeReady=%v pending=%v built=%d pubScale=%v",
				s.state, a.Publishes(), a.nativeReady, a.Pending(), len(s.built), a.publishedScale)
		}

		// Scale changes while root == nil stay unspun.
		a.SetScale(2.5)
		if a.Pending() {
			t.Fatal("Placeholder with nil root reported Pending() == true")
		}
		a.Update()
		if s.updateCalls != 0 || s.state != "placeholder" {
			t.Fatalf("nil-root Update ran updateIfActive: calls=%d state=%s", s.updateCalls, s.state)
		}

		// Staging a non-nil root in Placeholder makes Pending() == true, and the very
		// first safe Update promotes Rust Placeholder -> Active with full root + scale.
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Root1", Checked: -1,
			Children: []*platform.AXNode{{ID: "btn", Role: "button", Label: "Click", Checked: -1}},
		})
		if !a.Pending() {
			t.Fatal("expected Pending() == true after staging root in Placeholder")
		}
		a.Update()
		if s.state != "active" || s.updateCalls != 1 || s.wmCalls != 1 || len(s.built) != 1 ||
			a.stagedUpdate != nil || a.dirty || a.Pending() || a.publishedScale != 2.5 {
			t.Fatalf("Placeholder promotion mismatch: state=%s updates=%d wm=%d built=%+v staged=%v dirty=%v pending=%v scale=%v",
				s.state, s.updateCalls, s.wmCalls, s.built, a.stagedUpdate != nil, a.dirty, a.Pending(), a.publishedScale)
		}
		if s.built[0].rootID != rootID || s.built[0].scale != 2.5 ||
			!slices.Contains(s.built[0].labels, "Root1") || !slices.Contains(s.built[0].labels, "Click") {
			t.Fatalf("published initial tree mismatch: %+v", s.built[0])
		}
	})

	t.Run("placeholder-update-TextLines-SetRoot-nil-resets-and-promotes-next", func(t *testing.T) {
		s := newTriStateWindowsStub(t)
		h := &windowsStubHandler{
			text: platform.AccessibleText{ID: "notes", Lines: []platform.TextLine{{Start: 0, End: 3}}},
		}
		a := s.lib.NewWindowsAdapter(0x56, false, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
		defer a.Close()

		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || s.state != "placeholder" {
			t.Fatalf("failed to enter Placeholder: state=%s", s.state)
		}
		h.onTextLines = func(string) {
			a.SetRoot(nil)
		}
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "AbortedRoot", Checked: -1,
			Children: []*platform.AXNode{{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true}},
		})
		a.Update()

		if s.updateCalls != 0 || s.state != "placeholder" || len(s.built) != 0 || a.mapper.byID != nil || a.Pending() {
			t.Fatalf("Placeholder TextLines SetRoot(nil) failed: updates=%d state=%s built=%d byID=%v pending=%v",
				s.updateCalls, s.state, len(s.built), a.mapper.byID != nil, a.Pending())
		}

		// Subsequent non-nil SetRoot promotes Active with a fresh full tree.
		h.onTextLines = nil
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "NextRoot", Checked: -1,
			Children: []*platform.AXNode{{ID: "ok", Role: "button", Label: "OK", Checked: -1}},
		})
		if !a.Pending() {
			t.Fatal("expected Pending() == true for subsequent SetRoot after reset")
		}
		a.Update()
		if s.state != "active" || s.updateCalls != 1 || len(s.built) != 1 || s.built[0].rootID != rootID || a.Pending() ||
			!slices.Contains(s.built[0].labels, "NextRoot") || !slices.Contains(s.built[0].labels, "OK") {
			t.Fatalf("recovery promotion mismatch: state=%s updates=%d built=%+v pending=%v",
				s.state, s.updateCalls, s.built, a.Pending())
		}
	})

	t.Run("activateWindowsUpdate-TextLines-SetRoot-nil-and-latest", func(t *testing.T) {
		// Subcase A: SetRoot(nil) only -> returns 0 into Placeholder with clean mapper.
		s1 := newTriStateWindowsStub(t)
		h1 := &windowsStubHandler{text: platform.AccessibleText{ID: "notes", Lines: []platform.TextLine{{Start: 0, End: 3}}}}
		a1 := s1.lib.NewWindowsAdapter(0x57, false, 1, WindowsAdapterOptions{}, h1, func(func()) {}, func() {})
		defer a1.Close()
		h1.onTextLines = func(string) { a1.SetRoot(nil) }
		a1.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Init", Checked: -1,
			Children: []*platform.AXNode{{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true}},
		})
		if _, ok := a1.HandleWMGetObject(0, ^uintptr(24)); !ok {
			t.Fatal("HandleWMGetObject failed")
		}
		if s1.state != "placeholder" || !a1.nativeReady || a1.mapper.byID != nil || a1.Pending() || len(s1.built) != 0 {
			t.Fatalf("activate SetRoot(nil) mismatch: state=%s ready=%v byID=%v pending=%v built=%d",
				s1.state, a1.nativeReady, a1.mapper.byID != nil, a1.Pending(), len(s1.built))
		}
		h1.onTextLines = nil
		a1.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Final", Checked: -1})
		a1.Update()
		if s1.state != "active" || len(s1.built) != 1 || s1.built[0].rootID != rootID {
			t.Fatalf("follow-up Update promotion mismatch: state=%s built=%+v", s1.state, s1.built)
		}

		// Subcase B: SetRoot(nil) + SetRoot(Latest) -> delivers built initial tree, keeps Pending() == true for Latest.
		s2 := newTriStateWindowsStub(t)
		h2 := &windowsStubHandler{text: platform.AccessibleText{ID: "notes", Lines: []platform.TextLine{{Start: 0, End: 3}}}}
		a2 := s2.lib.NewWindowsAdapter(0x58, false, 1, WindowsAdapterOptions{}, h2, func(func()) {}, func() {})
		defer a2.Close()
		h2.onTextLines = func(string) {
			a2.SetRoot(nil)
			a2.SetRoot(&platform.AXNode{
				ID: "win", Role: "window", Label: "LatestRoot", Checked: -1,
				Children: []*platform.AXNode{{ID: "latest", Role: "button", Label: "LatestBtn", Checked: -1}},
			})
		}
		a2.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "FirstRoot", Checked: -1,
			Children: []*platform.AXNode{{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true}},
		})
		if _, ok := a2.HandleWMGetObject(0, ^uintptr(24)); !ok {
			t.Fatal("HandleWMGetObject subcase B failed")
		}
		if s2.state != "active" || !a2.nativeReady || !a2.Pending() || len(s2.built) != 1 || s2.built[0].rootID != rootID {
			t.Fatalf("activate SetRoot(nil)+SetRoot(Latest) mismatch: state=%s ready=%v pending=%v built=%+v",
				s2.state, a2.nativeReady, a2.Pending(), s2.built)
		}
		h2.onTextLines = nil
		a2.Update()
		if a2.Pending() || len(s2.built) != 2 || !slices.Contains(s2.built[1].labels, "LatestBtn") {
			t.Fatalf("rescheduled Update for Latest mismatch: pending=%v built=%+v", a2.Pending(), s2.built)
		}
	})

	t.Run("active-Update-TextLines-SetRoot-nil-delivers-delta-without-spin", func(t *testing.T) {
		s := newTriStateWindowsStub(t)
		h := &windowsStubHandler{text: platform.AccessibleText{ID: "notes", Lines: []platform.TextLine{{Start: 0, End: 3}}}}
		a := s.lib.NewWindowsAdapter(0x59, false, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
		defer a.Close()

		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Base", Checked: -1,
			Children: []*platform.AXNode{{ID: "base", Role: "button", Label: "BaseBtn", Checked: -1}},
		})
		if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok || s.state != "active" || len(s.built) != 1 {
			t.Fatalf("initial active setup failed: state=%s built=%d", s.state, len(s.built))
		}

		// Once Active (prepared.update.root == 0), TextLines calling SetRoot(nil)
		// must still deliver the mapped delta so Rust stays synced with mapper,
		// and leave Pending() == false so wmAmbiAX never spins while root == nil.
		h.onTextLines = func(string) {
			a.SetRoot(nil)
		}
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Transient", Checked: -1,
			Children: []*platform.AXNode{{ID: "notes", Role: "textfield", Label: "Notes", Value: "abc", Checked: -1, Focused: true}},
		})
		a.Update()
		if s.updateCalls != 1 || len(s.built) != 2 || s.built[1].rootID != 0 || a.root != nil || !a.dirty || a.Pending() {
			t.Fatalf("active SetRoot(nil) mismatch: updates=%d built=%+v root=%v dirty=%v pending=%v",
				s.updateCalls, s.built, a.root != nil, a.dirty, a.Pending())
		}

		// Subsequent SetRoot still emits an intact delta without losing updates.
		h.onTextLines = nil
		a.SetRoot(&platform.AXNode{
			ID: "win", Role: "window", Label: "Final", Checked: -1,
			Children: []*platform.AXNode{{ID: "after", Role: "button", Label: "AfterBtn", Checked: -1}},
		})
		if !a.Pending() {
			t.Fatal("expected Pending() == true after subsequent SetRoot")
		}
		a.Update()
		if s.updateCalls != 2 || len(s.built) != 3 || a.Pending() || !slices.Contains(s.built[2].labels, "AfterBtn") {
			t.Fatalf("post-nil SetRoot delta mismatch: updates=%d built=%+v pending=%v", s.updateCalls, s.built, a.Pending())
		}
	})
}

func TestWindowsAdapterAnnounceSlotAndPending(t *testing.T) {
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	type pushedNode struct {
		id       uint64
		role     role
		label    string
		live     *live
		children []uint64
	}
	var nextNode uintptr = 0x9000
	nodesByHandle := map[uintptr]*pushedNode{}
	var batches [][]pushedNode
	var curBatch []pushedNode

	lib.common.nodeNew = func(r role) uintptr {
		nextNode++
		nodesByHandle[nextNode] = &pushedNode{role: r}
		return nextNode
	}
	lib.common.setLabel = func(h uintptr, ptr *byte, n uintptr) {
		nodesByHandle[h].label = string(unsafe.Slice(ptr, int(n)))
	}
	lib.common.setLive = func(h uintptr, l live) {
		nodesByHandle[h].live = &l
	}
	lib.common.setChildren = func(h uintptr, count uintptr, ptr *uint64) {
		if count > 0 && ptr != nil {
			nodesByHandle[h].children = append([]uint64(nil), unsafe.Slice(ptr, int(count))...)
		}
	}
	lib.common.updateNew = func(uintptr, uint64) uintptr {
		curBatch = nil
		return 0x7001
	}
	lib.common.updatePush = func(_ uintptr, id uint64, native uintptr) {
		pn := *nodesByHandle[native]
		pn.id = id
		curBatch = append(curBatch, pn)
		batches = append(batches[:max(0, len(batches)-1)], curBatch)
	}
	baseUpdate := lib.platform.updateIfActive
	lib.platform.updateIfActive = func(handle, factory, token uintptr) uintptr {
		batches = append(batches, nil)
		return baseUpdate(handle, factory, token)
	}

	h := &windowsStubHandler{}
	textCalls := 0
	h.onTextLines = func(string) { textCalls++ }
	a := lib.NewWindowsAdapter(0x55, true, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
	defer a.Close()

	// Inactive: Announce is a zero-allocation no-op.
	allocs := testing.AllocsPerRun(100, func() {
		a.Announce("Inactive", false)
	})
	if allocs != 0 || a.Pending() {
		t.Fatalf("inactive WindowsAdapter.Announce allocs=%v pending=%v, want 0/false", allocs, a.Pending())
	}

	// Activate as placeholder (root == nil): Announce does not spin Pending.
	if _, ok := a.HandleWMGetObject(0, ^uintptr(24)); !ok {
		t.Fatal("failed to activate adapter")
	}
	a.Announce("No root yet", false)
	if a.Pending() {
		t.Fatal("placeholder WindowsAdapter (root==nil) reported Pending()==true")
	}

	// Install root: first Update delivers initial tree without consuming the
	// announcement queue; Pending() remains true for the incremental step.
	batches = nil
	a.SetRoot(&platform.AXNode{
		ID: "win", Role: "window", Label: "Main", Checked: -1,
		Children: []*platform.AXNode{
			{ID: "btn", Role: "button", Label: "OK", Focused: true, Checked: -1},
		},
	})
	if !a.Pending() {
		t.Fatal("expected Pending()==true after SetRoot")
	}
	a.Update()
	if !a.Pending() || len(batches) != 1 || a.mapper.announce.id != 0 {
		t.Fatalf("after initial Update: pending=%v batches=%d slotID=%d, want true/1/0",
			a.Pending(), len(batches), a.mapper.announce.id)
	}
	// Second Update flushes the initial announcement as an incremental delta.
	a.Update()
	if a.Pending() || len(batches) != 2 {
		t.Fatalf("after incremental announce Update: pending=%v batches=%d, want false/2", a.Pending(), len(batches))
	}
	slotID := a.mapper.announce.id
	if slotID == 0 {
		t.Fatal("slotID not allocated")
	}

	findPushed := func(batch []pushedNode, id uint64) (pushedNode, bool) {
		for _, pn := range batch {
			if pn.id == id {
				return pn, true
			}
		}
		return pushedNode{}, false
	}
	firstStep, ok := findPushed(batches[1], slotID)
	if !ok || firstStep.role != roleStatus || firstStep.label != "No root yet" || firstStep.live == nil || *firstStep.live != livePolite {
		t.Fatalf("Windows first delta step = ok=%v %+v", ok, firstStep)
	}

	// Same-text repeat queues two safe-point updates: Pending stays true until second Update.
	batches = nil
	textBefore := textCalls
	a.Announce("No root yet", true)
	if !a.Pending() {
		t.Fatal("expected Pending()==true after same-text Announce")
	}
	a.Update()
	if !a.Pending() || len(batches) != 1 || textCalls != textBefore {
		t.Fatalf("after step 1 Update: pending=%v batches=%d textCalls=%d->%d", a.Pending(), len(batches), textBefore, textCalls)
	}
	step1, ok := findPushed(batches[0], slotID)
	if !ok || step1.label != "" || step1.live == nil || *step1.live != liveOff {
		t.Fatalf("Windows clear step = ok=%v %+v", ok, step1)
	}
	a.Update()
	if a.Pending() || len(batches) != 2 || textCalls != textBefore {
		t.Fatalf("after step 2 Update: pending=%v batches=%d textCalls=%d->%d", a.Pending(), len(batches), textBefore, textCalls)
	}
	step2, ok := findPushed(batches[1], slotID)
	if !ok || step2.label != "No root yet" || step2.live == nil || *step2.live != liveAssertive {
		t.Fatalf("Windows reemit step = ok=%v %+v", ok, step2)
	}

	// Scale change re-emitting root keeps slotID attached in root.children.
	batches = nil
	a.SetScale(2.0)
	a.Update()
	if len(batches) != 1 {
		t.Fatalf("scale Update batches = %d, want 1", len(batches))
	}
	rootScaled, ok := findPushed(batches[0], rootID)
	if !ok || len(rootScaled.children) == 0 || rootScaled.children[len(rootScaled.children)-1] != slotID {
		t.Fatalf("scale update dropped slotID %d from root children: ok=%v %+v", slotID, ok, rootScaled)
	}

	// ClearAnnouncements discards the remaining repeat step (e.g. on Hide) while
	// preserving subsequent ordinary root updates.
	a.Announce("No root yet", false)
	a.Update() // runs clear step, leaving re-emit step pending
	if !a.Pending() {
		t.Fatal("expected Pending()==true before step 2")
	}
	a.ClearAnnouncements()
	if a.Pending() {
		t.Fatal("Pending() stayed true after ClearAnnouncements")
	}
	batches = nil
	a.Update()
	if len(batches) != 0 {
		t.Fatalf("Update emitted %d batches after ClearAnnouncements", len(batches))
	}
	a.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Updated", Checked: -1})
	a.Update()
	if len(batches) != 1 {
		t.Fatalf("ordinary SetRoot after ClearAnnouncements emitted %d batches", len(batches))
	}
	if _, leaked := findPushed(batches[0], slotID); leaked {
		t.Fatal("cancelled announcement emitted stale slot node during SetRoot")
	}
}

func TestWindowsAdapterPlaceholderCanceledInitialTreePreservesAnnouncements(t *testing.T) {
	for _, viaActivation := range []bool{false, true} {
		name := "via-Update"
		if viaActivation {
			name = "via-WMGetObject-activation"
		}
		t.Run(name, func(t *testing.T) {
			lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
			var labels []string
			var nextNode uintptr = 0x9500
			nodeLabels := map[uintptr]string{}
			lib.common.nodeNew = func(role) uintptr {
				nextNode++
				return nextNode
			}
			lib.common.setLabel = func(h uintptr, ptr *byte, n uintptr) {
				nodeLabels[h] = string(unsafe.Slice(ptr, int(n)))
			}
			lib.common.updatePush = func(_ uintptr, _ uint64, native uintptr) {
				if lbl := nodeLabels[native]; lbl != "" {
					labels = append(labels, lbl)
				}
			}

			var adapter *WindowsAdapter
			canceled := false
			h := &windowsStubHandler{
				onTextLines: func(string) {
					if !canceled {
						canceled = true
						adapter.SetRoot(nil)
					}
				},
			}
			adapter = lib.NewWindowsAdapter(0x66, true, 1, WindowsAdapterOptions{}, h, func(func()) {}, func() {})
			defer adapter.Close()

			inputRoot := &platform.AXNode{
				ID: "win", Role: "window", Label: "Main", Checked: -1,
				Children: []*platform.AXNode{
					{ID: "ed", Role: "textfield", Label: "Editor", Focused: true, Checked: -1},
				},
			}

			if viaActivation {
				// Pre-queue while inactive is a no-op, so activate as placeholder first,
				// enqueue announcement, then trigger canceled initial tree via activation callback.
				if _, ok := adapter.HandleWMGetObject(0, ^uintptr(24)); !ok {
					t.Fatal("placeholder activation failed")
				}
				adapter.Announce("Queued before cancel", false)
				adapter.SetRoot(inputRoot)
				// Simulate activation callback path directly while adapter is still unpublished.
				if got := activateWindowsUpdate(adapter.registration.token); got != 0 {
					t.Fatalf("canceled activateWindowsUpdate returned %#x, want 0", got)
				}
			} else {
				if _, ok := adapter.HandleWMGetObject(0, ^uintptr(24)); !ok {
					t.Fatal("placeholder activation failed")
				}
				adapter.Announce("Queued before cancel", false)
				adapter.SetRoot(inputRoot)
				adapter.Update()
			}

			if !canceled || !adapter.mapper.hasPendingAnnouncement() {
				t.Fatalf("canceled initial tree dropped queued announcement: canceled=%v pendingAnnounce=%v",
					canceled, adapter.mapper.hasPendingAnnouncement())
			}

			labels = nil
			adapter.SetRoot(&platform.AXNode{ID: "win", Role: "window", Label: "Recovered", Checked: -1})
			adapter.Update() // publishes initial tree (holds announcement)
			if !adapter.Pending() {
				t.Fatal("expected Pending()==true after recovered initial tree to deliver preserved announcement")
			}
			adapter.Update() // flushes preserved announcement
			if !slices.Contains(labels, "Queued before cancel") {
				t.Fatalf("preserved announcement was not delivered after recovery: labels=%v", labels)
			}
		})
	}
}

func TestWindowsQueuedActions(t *testing.T) {
	lib, _ := newStubWindowsLibrary(nil, nil, nil, nil)
	h := &queuedActionHandler{}
	a := lib.NewWindowsAdapter(7, true, 1, WindowsAdapterOptions{}, h, h.post, nil)
	defer a.Close()
	a.HandleWMGetObject(0, ^uintptr(24))
	testQueuedActions(t, h, &a.mapper, func(root *platform.AXNode) {
		a.SetRoot(root)
		a.Update()
	}, func(request *nativeActionRequest) {
		dispatchWindowsAction(lib, request, a.registration.token)
	})
}
