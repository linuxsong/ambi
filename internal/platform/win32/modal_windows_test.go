//go:build windows

package win32

import (
	"context"
	"runtime"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestWin32FlashWInfoLayoutAndRequiredProcs(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(flashWInfo{}); got != 32 {
			t.Fatalf("64-bit sizeof(flashWInfo) = %d, want 32", got)
		}
	} else if got := unsafe.Sizeof(flashWInfo{}); got != 20 {
		t.Fatalf("32-bit sizeof(flashWInfo) = %d, want 20", got)
	}
	for _, proc := range []*windows.LazyProc{
		procEnableWindow, procFlashWindowEx, procGetForegroundWindow,
		procGetWindow, procIsWindowEnabled, procMessageBeep, procSetActiveWindow,
	} {
		if !slices.Contains(requiredProcs, proc) {
			t.Fatalf("requiredProcs is missing %v", proc.Name)
		}
	}
}

func TestWin32WindowCreationAndDialogParentValidation(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := &plat{running: true, windows: make(map[uintptr]*window)}
	p.setThread(windows.GetCurrentThreadId())

	otherPlat := &plat{running: true, windows: make(map[uintptr]*window)}
	validHandler := &recorder{}
	closedParent := &window{p: p, hwnd: 0x1001, closed: true}
	destroyedParent := &window{p: p, hwnd: 0x1002, destroyed: true}
	zeroHWNDParent := &window{p: p}
	trayParent := &window{p: p, hwnd: 0x1003, panel: &trayPanel{}}
	foreignParent := &window{p: otherPlat, hwnd: 0x1004}
	validParent := &window{p: p, hwnd: 0x1005}
	p.windows[validParent.hwnd] = validParent

	invalidCases := []struct {
		name string
		opts platform.WindowOptions
	}{
		{"invalid kind", platform.WindowOptions{Kind: platform.WindowKindUtility + 1}},
		{"invalid modality", platform.WindowOptions{Modal: platform.WindowModalityApplication + 1}},
		{"window modal without parent", platform.WindowOptions{Modal: platform.WindowModalityWindow}},
		{"closed parent", platform.WindowOptions{Parent: closedParent}},
		{"destroyed parent", platform.WindowOptions{Parent: destroyedParent}},
		{"zero hwnd parent", platform.WindowOptions{Parent: zeroHWNDParent}},
		{"tray panel parent", platform.WindowOptions{Parent: trayParent}},
		{"foreign platform parent", platform.WindowOptions{Parent: foreignParent}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			p.setThread(windows.GetCurrentThreadId())
			if _, err := p.NewWindow(tc.opts, validHandler); err == nil {
				t.Fatalf("NewWindow(%+v) succeeded, want validation error", tc.opts)
			}
		})
	}
	p.setThread(windows.GetCurrentThreadId())

	gotParent, err := validateWindowCreationOptions(p, platform.WindowOptions{
		Parent: validParent,
		Kind:   platform.WindowKindDialog,
		Modal:  platform.WindowModalityWindow,
	})
	if err != nil || gotParent != validParent {
		t.Fatalf("validateWindowCreationOptions valid = (%v, %v), want (%v, nil)", gotParent, err, validParent)
	}

	for _, invalid := range []platform.Window{closedParent, destroyedParent, trayParent, foreignParent} {
		var openErr error
		var saveErr error
		p.OpenFiles(context.Background(), platform.OpenOptions{Parent: invalid}, func(_ []string, err error) {
			openErr = err
		})
		p.SaveFile(context.Background(), platform.SaveOptions{Parent: invalid}, func(_ string, err error) {
			saveErr = err
		})
		drainWin32Posted(p)
		if openErr == nil {
			t.Fatalf("OpenFiles with invalid parent %#v succeeded", invalid)
		}
		if saveErr == nil {
			t.Fatalf("SaveFile with invalid parent %#v succeeded", invalid)
		}
		if p.dialogBusy {
			t.Fatal("dialogBusy set after rejecting invalid parent")
		}
	}
}

func TestWin32PostOrderShutdownAndChildDeferredDestroy(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := &plat{running: true, windows: make(map[uintptr]*window)}
	p.setThread(windows.GetCurrentThreadId())

	root := &window{p: p, h: &recorder{}, hwnd: 0x2001}
	mid := &window{p: p, h: &recorder{}, hwnd: 0x2002}
	leaf := &window{p: p, h: &recorder{}, hwnd: 0x2003}
	sibling := &window{p: p, h: &recorder{}, hwnd: 0x2004}
	p.windows[root.hwnd] = root
	p.windows[mid.hwnd] = mid
	p.windows[leaf.hwnd] = leaf
	p.windows[sibling.hwnd] = sibling
	p.order = []*window{root, mid, leaf, sibling}

	mid.attachToParentModel(root)
	leaf.attachToParentModel(mid)
	// Self and cycle attachments must be rejected safely.
	root.attachToParentModel(leaf)
	root.attachToParentModel(root)
	if root.parent != nil || !leaf.isDescendantOf(root) {
		t.Fatalf("parent tree invariant broken: root.parent=%v leaf.desc=%v", root.parent, leaf.isDescendantOf(root))
	}

	po := postOrderWin32Windows(p.order)
	idx := func(target *window) int { return slices.Index(po, target) }
	if idx(leaf) >= idx(mid) || idx(mid) >= idx(root) {
		t.Fatalf("postOrderWin32Windows = %v, want leaf < mid < root", po)
	}

	t.Run("parent pending destroy waits for held closing child then flushes bottom-up", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p.setThread(windows.GetCurrentThreadId())
		destroyed := withStubDestroyWindow(t)
		relLeaf := leaf.HoldDestroy()
		if relLeaf == nil {
			t.Fatal("HoldDestroy returned nil")
		}

		// Close parent-first order deliberately in pendingDestroys to exercise out-of-order queue.
		root.closed, mid.closed, leaf.closed = true, true, true
		root.destroyPending, mid.destroyPending, leaf.destroyPending = true, true, true
		p.trackPendingDestroy(root)
		p.trackPendingDestroy(mid)
		p.trackPendingDestroy(leaf)

		p.flushPendingDestroys()
		if len(*destroyed) != 0 {
			t.Fatalf("parent/mid destroyed while leaf held: %v", *destroyed)
		}

		// Once leaf's HoldDestroy releases, flushing destroys leaf -> mid -> root in one pass.
		relLeaf()
		p.flushPendingDestroys()
		want := []uintptr{0x2003, 0x2002, 0x2001}
		if !slices.Equal(*destroyed, want) {
			t.Fatalf("destroyed order = %#x, want %#x", *destroyed, want)
		}
		if len(p.pendingDestroys) != 0 || root.children != nil || mid.parent != nil || leaf.parent != nil {
			t.Fatalf("tree/pending state not cleaned: pending=%d rootChildren=%d midParent=%v leafParent=%v",
				len(p.pendingDestroys), len(root.children), mid.parent, leaf.parent)
		}
	})

	t.Run("failed child DestroyWindow retries only once per flush without draining retry budget", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p.setThread(windows.GetCurrentThreadId())
		var attempts []uintptr
		failOnce := true
		prev := destroyWindowFn
		destroyWindowFn = func(hwnd uintptr) bool {
			attempts = append(attempts, hwnd)
			if hwnd == 0x3002 && failOnce {
				failOnce = false
				return false
			}
			return true
		}
		defer func() { destroyWindowFn = prev }()

		par := &window{p: p, h: &recorder{}, hwnd: 0x3001, closed: true, destroyPending: true}
		ch := &window{p: p, h: &recorder{}, hwnd: 0x3002, closed: true, destroyPending: true}
		ch.attachToParentModel(par)
		p.windows[par.hwnd] = par
		p.windows[ch.hwnd] = ch
		p.trackPendingDestroy(par)
		p.trackPendingDestroy(ch)

		p.flushPendingDestroys()
		if !slices.Equal(attempts, []uintptr{0x3002}) || ch.destroyFailures != 1 || ch.destroyed || par.destroyed {
			t.Fatalf("after first flush: attempts=%#x ch.failures=%d ch.destroyed=%v par.destroyed=%v",
				attempts, ch.destroyFailures, ch.destroyed, par.destroyed)
		}

		p.flushPendingDestroys()
		if !slices.Equal(attempts, []uintptr{0x3002, 0x3002, 0x3001}) || !ch.destroyed || !par.destroyed {
			t.Fatalf("after second flush: attempts=%#x ch.destroyed=%v par.destroyed=%v",
				attempts, ch.destroyed, par.destroyed)
		}
	})
}

func TestWin32ModalBounceTargetResolution(t *testing.T) {
	t.Run("nested window modal and hidden intermediate ancestor", func(t *testing.T) {
		p := &plat{running: true, windows: make(map[uintptr]*window)}
		root := &window{p: p, modalBlocked: true}
		midNone := &window{p: p, modality: platform.WindowModalityNone, modalBlocked: true}
		m1 := &window{p: p, modality: platform.WindowModalityWindow, modalBlocked: true}
		m2 := &window{p: p, modality: platform.WindowModalityWindow}
		midNone.attachToParentModel(root)
		m1.attachToParentModel(midNone)
		m2.attachToParentModel(m1)
		p.order = []*window{root, midNone, m1, m2}

		if got := root.modalBounceTarget(); got != m2 {
			t.Fatalf("Root -> MidNone -> M1 -> M2 bounce = %p, want m2=%p", got, m2)
		}
		if got := midNone.modalBounceTarget(); got != m2 {
			t.Fatalf("MidNone bounce = %p, want m2=%p", got, m2)
		}
		m2.hidden = true
		if got := root.modalBounceTarget(); got != m1 {
			t.Fatalf("hidden leaf fallback = %p, want m1=%p", got, m1)
		}
		// Hiding non-modal parent midNone hides the window-modal chain under it.
		midNone.hidden = true
		if got := root.modalBounceTarget(); got != nil {
			t.Fatalf("hidden intermediate ancestor still returned %p, want nil", got)
		}
	})

	t.Run("app modal subtree with non-modal bridge and multi-branch order", func(t *testing.T) {
		p := &plat{running: true, windows: make(map[uintptr]*window)}
		unrelated := &window{p: p, modalBlocked: true}
		appModal := &window{p: p, modality: platform.WindowModalityApplication, modalBlocked: true}
		c1 := &window{p: p, modality: platform.WindowModalityNone, modalBlocked: true}
		m1 := &window{p: p, modality: platform.WindowModalityWindow}
		m2 := &window{p: p, modality: platform.WindowModalityWindow}
		c1.attachToParentModel(appModal)
		m1.attachToParentModel(c1)
		m2.attachToParentModel(appModal)
		p.order = []*window{unrelated, appModal, c1, m1, m2}

		// M2 was opened after M1, so AppModal and unrelated windows bounce to M2.
		if got := unrelated.modalBounceTarget(); got != m2 {
			t.Fatalf("unrelated bounce = %p, want newest branch m2=%p", got, m2)
		}
		if got := appModal.modalBounceTarget(); got != m2 {
			t.Fatalf("appModal bounce = %p, want newest branch m2=%p", got, m2)
		}
		// C1 is inside appModal's subtree and blocked specifically by its descendant M1.
		if got := c1.modalBounceTarget(); got != m1 {
			t.Fatalf("c1 bounce = %p, want descendant m1=%p", got, m1)
		}
		// Excluding M2 (closing/hiding M2) resolves the remaining active sibling M1.
		if got := appModal.modalBounceTargetExcluding(m2); got != m1 {
			t.Fatalf("appModal excluding m2 = %p, want m1=%p", got, m1)
		}
		m2.closed = true
		if got := unrelated.modalBounceTarget(); got != m1 {
			t.Fatalf("unrelated after m2 closed = %p, want m1=%p", got, m1)
		}
		m1.closed = true
		appModal.modalBlocked = false
		if got := unrelated.modalBounceTarget(); got != appModal {
			t.Fatalf("unrelated after subtree modals closed = %p, want appModal=%p", got, appModal)
		}
	})
}

func TestWin32ModalPredicatesDialogOwnershipAndEmptyFlush(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := &plat{running: true, windows: make(map[uintptr]*window)}
	p.setThread(windows.GetCurrentThreadId())

	docA := &window{p: p, hwnd: 0x4101}
	childA := &window{p: p, hwnd: 0x4102}
	grandA := &window{p: p, hwnd: 0x4103}
	docB := &window{p: p, hwnd: 0x4201}
	trayWin := &window{p: p, hwnd: 0x4301, panel: &trayPanel{}}
	childA.attachToParentModel(docA)
	grandA.attachToParentModel(childA)
	for _, w := range []*window{docA, childA, grandA, docB, trayWin} {
		p.windows[w.hwnd] = w
	}

	// Named predicates.
	if !docA.isLive() || !docA.isLiveVisible() || !docA.isLiveRegular() {
		t.Fatal("open regular window failed live predicates")
	}
	if !trayWin.isLive() || !trayWin.isLiveVisible() || trayWin.isLiveRegular() {
		t.Fatal("tray window should be live/visible but not regular")
	}
	docA.hidden = true
	if !docA.isLive() || docA.isLiveVisible() || !docA.isLiveRegular() {
		t.Fatal("hidden window failed predicates")
	}
	docA.hidden = false

	// Branch-scoped COM dialog ownership.
	p.dialog = 99
	p.dialogOwner = grandA.hwnd
	if !grandA.ownsDialogOwner() || !childA.ownsDialogOwner() || !docA.ownsDialogOwner() {
		t.Fatal("dialog owner and its ancestors must report ownsDialogOwner=true")
	}
	if docB.ownsDialogOwner() {
		t.Fatal("unrelated document window must not report ownsDialogOwner=true")
	}
	p.dialog = 0
	if docA.ownsDialogOwner() || grandA.ownsDialogOwner() {
		t.Fatal("ownsDialogOwner must be false when no dialog is active")
	}

	// Empty pendingDestroys fast path allocates nothing and does not touch DestroyWindow.
	destroyed := withStubDestroyWindow(t)
	allocs := testing.AllocsPerRun(50, func() {
		p.flushPendingDestroys()
	})
	if allocs != 0 || len(*destroyed) != 0 {
		t.Fatalf("empty flushPendingDestroys allocs=%v destroyed=%v, want 0 / empty", allocs, *destroyed)
	}

	// canDestroyNow unifies menuWindow, destroyHolds, and child-pending checks.
	docA.closed = true
	docA.destroyPending = true
	if !docA.canDestroyNow() {
		t.Fatal("closed pending window without holds should be destroyable")
	}
	p.menuWindow = docA
	if docA.canDestroyNow() {
		t.Fatal("active menuWindow must not be destroyable")
	}
	p.menuWindow = nil
	rel := childA.HoldDestroy()
	if docA.canDestroyNow() {
		t.Fatal("parent with held child must not be destroyable")
	}
	rel()
	if !docA.canDestroyNow() {
		t.Fatal("parent should be destroyable once child hold releases")
	}
}

type win32PanicPointerEvent struct {
	id    int
	phase platform.PointerPhase
}

type win32PanicPointerHandler struct {
	recorder
	panicOnce bool
	events    []win32PanicPointerEvent
}

func (h *win32PanicPointerHandler) Pointer(e platform.PointerEvent) {
	h.events = append(h.events, win32PanicPointerEvent{id: e.PointerID, phase: e.Phase})
	if e.Phase == platform.PointerCancel && h.panicOnce {
		h.panicOnce = false
		panic("win32_pointer_cancel_boom")
	}
}

func TestWin32ModalFirstShowAndNonActivating(t *testing.T) {
	var _ platform.NonActivatingShowWindow = (*window)(nil)

	p := &plat{running: true, windows: make(map[uintptr]*window)}
	rootHidden := &window{p: p, hwnd: 0x3001, hidden: true}
	hiddenAncModal := &window{
		p: p, hwnd: 0x3002, parent: rootHidden,
		kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication,
	}
	q0 := &window{p: p, hwnd: 0x3003, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
	q1 := &window{p: p, hwnd: 0x3004, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication}
	q1Child := &window{p: p, hwnd: 0x3005, parent: q1, kind: platform.WindowKindDialog, modality: platform.WindowModalityWindow}
	plain := &window{p: p, hwnd: 0x3006}

	// activeAppModal skips an application-modal window whose continuous modal ancestor is hidden.
	p.order = []*window{rootHidden, hiddenAncModal}
	if got := p.activeAppModal(nil); got != nil {
		t.Fatalf("activeAppModal with hidden ancestor = %v, want nil", got)
	}

	// Dual AppModal [q0, q1] ordering: q0 is blocked by q1 (descending to q1Child), q1 has no higher blocker.
	p.order = []*window{plain, q0, q1, q1Child}
	if got := p.higherPriorityModalBlockerFor(q0); got != q1Child {
		t.Fatalf("higherPriorityModalBlockerFor(q0) = %v, want q1Child", got)
	}
	if got := p.higherPriorityModalBlockerFor(plain); got != q1Child {
		t.Fatalf("higherPriorityModalBlockerFor(plain) = %v, want q1Child", got)
	}
	if got := p.higherPriorityModalBlockerFor(q1); got != nil {
		t.Fatalf("higherPriorityModalBlockerFor(q1) = %v, want nil", got)
	}
	if got := p.higherPriorityModalBlockerFor(q1Child); got != nil {
		t.Fatalf("higherPriorityModalBlockerFor(q1Child) = %v, want nil", got)
	}

	// hasPendingInitialState reports true only for PendingMaximized and PendingFullScreen.
	if (&window{geomPhase: win32PhaseIdle}).hasPendingInitialState() {
		t.Fatal("win32PhaseIdle must not report pending initial state")
	}
	if !(&window{geomPhase: win32PhasePendingMaximized}).hasPendingInitialState() {
		t.Fatal("win32PhasePendingMaximized must report pending initial state")
	}
	if !(&window{geomPhase: win32PhasePendingFullScreen}).hasPendingInitialState() {
		t.Fatal("win32PhasePendingFullScreen must report pending initial state")
	}

	// SetModalBlocked panic rollback: with two active contact pointers, panicking on
	// the first PointerCancel rolls back modalBlocked while keeping remaining terminal
	// events queued in pointers.entries; retrying SetModalBlocked(true) directly (with
	// no manual refill) never duplicates pointer 1's Cancel and finishes emitting
	// pointer 1's Leave plus pointer 2's Cancel and Leave.
	h := &win32PanicPointerHandler{panicOnce: true}
	pw := &window{
		p:         p,
		h:         h,
		geomPhase: win32PhasePendingMaximized,
	}
	pw.pointers.touchPrimaryActive = true
	pw.pointers.entries = []win32PointerEntry{
		{osID: 1, pointerID: 1, typ: platform.PointerTouch, primary: true, inContact: true, buttons: platform.PointerButtonsPrimary},
		{osID: 2, pointerID: 2, typ: platform.PointerTouch, primary: false, inContact: true, buttons: platform.PointerButtonsPrimary},
	}
	var pv any
	func() {
		defer func() { pv = recover() }()
		pw.SetModalBlocked(true)
	}()
	if pv != "win32_pointer_cancel_boom" {
		t.Fatalf("expected win32_pointer_cancel_boom, got %v", pv)
	}
	if pw.modalBlocked {
		t.Fatal("SetModalBlocked failed to roll back modalBlocked on panic")
	}
	if p.uiBusy != 0 {
		t.Fatalf("p.uiBusy leaked after pointer cancel panic: got %d, want 0", p.uiBusy)
	}
	if len(pw.pointers.entries) != 2 || pw.pointers.entries[0].isContact() || !pw.pointers.entries[1].isContact() {
		t.Fatalf("entries after mid-cancel panic mismatch: %+v", pw.pointers.entries)
	}
	pw.SetModalBlocked(true)
	wantEvents := []win32PanicPointerEvent{
		{id: 1, phase: platform.PointerCancel},
		{id: 1, phase: platform.PointerLeave},
		{id: 2, phase: platform.PointerCancel},
		{id: 2, phase: platform.PointerLeave},
	}
	if !pw.modalBlocked || p.uiBusy != 0 || len(pw.pointers.entries) != 0 || !slices.Equal(h.events, wantEvents) {
		t.Fatalf("SetModalBlocked retry mismatch: blocked=%v uiBusy=%d remaining=%d events=%+v want=%+v",
			pw.modalBlocked, p.uiBusy, len(pw.pointers.entries), h.events, wantEvents)
	}
	// Unblocking with w.p == nil and pending initial state must not panic.
	pwNil := &window{
		modalBlocked: true,
		geomPhase:    win32PhasePendingMaximized,
	}
	pwNil.SetModalBlocked(false)
	if pwNil.modalBlocked {
		t.Fatal("SetModalBlocked(false) with nil plat did not clear modalBlocked")
	}
}

func TestWin32DeferredInitialStateModalAndGeometryGuards(t *testing.T) {
	p := &plat{running: true, windows: make(map[uintptr]*window)}
	appModal := &window{
		p: p, hwnd: 0x4001, kind: platform.WindowKindDialog, modality: platform.WindowModalityApplication,
	}
	target := &window{
		p: p, hwnd: 0x4002, style: wsMaximizeBox, geomPhase: win32PhasePendingMaximized,
	}
	p.order = []*window{target, appModal}

	// applyPendingInitialState must preserve geomPhase when modalBlocked or blocked by an active AppModal.
	target.applyPendingInitialState()
	if target.geomPhase != win32PhasePendingMaximized {
		t.Fatalf("applyPendingInitialState cleared PendingMaximized under active AppModal: %v", target.geomPhase)
	}
	target.geomPhase = win32PhasePendingFullScreen
	target.applyPendingInitialState()
	if target.geomPhase != win32PhasePendingFullScreen {
		t.Fatalf("applyPendingInitialState cleared PendingFullScreen under active AppModal: %v", target.geomPhase)
	}
	p.order = []*window{target}
	target.modalBlocked = true
	target.applyPendingInitialState()
	if target.geomPhase != win32PhasePendingFullScreen {
		t.Fatalf("applyPendingInitialState cleared PendingFullScreen while modalBlocked: %v", target.geomPhase)
	}
	target.modalBlocked = false

	// SetFullScreen(false) clears win32PhasePendingFullScreen back to win32PhaseIdle.
	wFS := &window{style: wsMaximizeBox, geomPhase: win32PhasePendingFullScreen}
	wFS.SetFullScreen(false)
	if wFS.geomPhase != win32PhaseIdle {
		t.Fatalf("SetFullScreen(false) geomPhase = %v, want win32PhaseIdle", wFS.geomPhase)
	}

	// SetMaximized(true) preserves PendingFullScreen when !canMaximize(), clears when canMaximize().
	wNoMax := &window{style: 0, geomPhase: win32PhasePendingFullScreen}
	wNoMax.SetMaximized(true)
	if wNoMax.geomPhase != win32PhasePendingFullScreen {
		t.Fatalf("SetMaximized(true) on non-maximizable cleared PendingFullScreen: %v", wNoMax.geomPhase)
	}
	wMax := &window{style: wsMaximizeBox, geomPhase: win32PhasePendingFullScreen}
	wMax.SetMaximized(true)
	if wMax.geomPhase != win32PhaseIdle {
		t.Fatalf("SetMaximized(true) did not clear PendingFullScreen: %v", wMax.geomPhase)
	}

	// resized(sizeMaximized, ...) invalidates both PendingMaximized and PendingFullScreen.
	for _, initPhase := range []win32GeometryPhase{win32PhasePendingMaximized, win32PhasePendingFullScreen} {
		wSz := &window{
			p: p, h: &recorder{}, ready: true, reportedState: platform.WindowStateNormal,
			geomPhase: initPhase,
		}
		wSz.resized(sizeMaximized, 0)
		if wSz.geomPhase != win32PhaseIdle {
			t.Fatalf("resized(sizeMaximized) did not clear %v: got %v", initPhase, wSz.geomPhase)
		}
	}

	// handleActivate posts deferred initial-state check for PendingFullScreen as well as PendingMaximized.
	wAct := &window{p: p, h: &recorder{}, geomPhase: win32PhasePendingFullScreen}
	if !wAct.handleActivate(1, 0) {
		t.Fatal("handleActivate(WA_ACTIVE) returned false unexpectedly")
	}
	p.mu.Lock()
	queued := len(p.queue)
	p.queue = nil
	p.mu.Unlock()
	if queued == 0 {
		t.Fatal("handleActivate(WA_ACTIVE) did not post applyPendingInitialStateIfSafe for PendingFullScreen")
	}

	// First-show callback cancellation/override preserves cancellation across restorePhase.
	wInitMax := &window{style: wsMaximizeBox, geomPhase: win32BeginFirstShowPhase(win32PhasePendingMaximized)}
	wInitMax.SetMaximized(false)
	if got := win32RestoreFirstShowPhase(wInitMax.geomPhase, win32PhasePendingMaximized); got != win32PhaseIdle {
		t.Fatalf("first-show SetMaximized(false) restored to %v, want win32PhaseIdle", got)
	}
	wInitFS := &window{style: wsMaximizeBox, geomPhase: win32BeginFirstShowPhase(win32PhasePendingFullScreen)}
	wInitFS.SetFullScreen(false)
	if got := win32RestoreFirstShowPhase(wInitFS.geomPhase, win32PhasePendingFullScreen); got != win32PhaseIdle {
		t.Fatalf("first-show SetFullScreen(false) restored to %v, want win32PhaseIdle", got)
	}
	wInitOverride := &window{style: wsMaximizeBox, geomPhase: win32BeginFirstShowPhase(win32PhasePendingFullScreen)}
	wInitOverride.SetMaximized(true)
	if got := win32RestoreFirstShowPhase(wInitOverride.geomPhase, win32PhasePendingFullScreen); got != win32PhaseIdle {
		t.Fatalf("first-show SetMaximized(true) override restored to %v, want win32PhaseIdle", got)
	}

	// SetMaximized(false) and SetFullScreen(false) cancel pending phases even when hidden, modal-blocked, or minimized.
	cancelGuards := []struct {
		name         string
		hidden       bool
		modalBlocked bool
		minimized    bool
	}{
		{"hidden", true, false, false},
		{"modal_blocked", false, true, false},
		{"minimized", false, false, true},
	}
	for _, g := range cancelGuards {
		wUnmax := &window{
			style: wsMaximizeBox, hidden: g.hidden, modalBlocked: g.modalBlocked, minimized: g.minimized,
			geomPhase: win32PhasePendingMaximized,
		}
		wUnmax.SetMaximized(false)
		if wUnmax.geomPhase != win32PhaseIdle {
			t.Fatalf("%s SetMaximized(false) left geomPhase=%v, want win32PhaseIdle", g.name, wUnmax.geomPhase)
		}
		wExitFS := &window{
			style: wsMaximizeBox, hidden: g.hidden, modalBlocked: g.modalBlocked, minimized: g.minimized,
			geomPhase: win32PhasePendingFullScreen,
		}
		wExitFS.SetFullScreen(false)
		if wExitFS.geomPhase != win32PhaseIdle {
			t.Fatalf("%s SetFullScreen(false) left geomPhase=%v, want win32PhaseIdle", g.name, wExitFS.geomPhase)
		}
	}
}

func TestWin32TeardownCompletesOnPointerCancelPanic(t *testing.T) {
	_ = withStubDestroyWindow(t)

	// (a) Hide() post-hide cancelAllPointers panic still drains remaining pointers,
	// delivers VisibilityChanged(false), restores p.uiBusy == 0, and rethrows first panic.
	pHide := &plat{windows: make(map[uintptr]*window)}
	hHide := &win32PointerSpyHandler{}
	var wHide *window
	hHide.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			// Seed pointer after Hide()'s pre-hide cancelAllPointers so post-hide
			// cancelAllPointersRecover runs after w.hidden = true.
			seedActiveTouch(wHide, 10)
		}
	}
	hHide.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			panic("hide_post_pointer_boom")
		}
	}
	wHide = &window{p: pHide, h: hHide, ready: true}
	wHide.drop = &dropTargetState{w: wHide, active: true}
	var pvHide any
	func() {
		defer func() { pvHide = recover() }()
		wHide.Hide()
	}()
	if pvHide != "hide_post_pointer_boom" {
		t.Fatalf("Hide panic = %v, want hide_post_pointer_boom", pvHide)
	}
	if !wHide.hidden || len(wHide.pointers.entries) != 0 || pHide.uiBusy != 0 ||
		len(hHide.visibility) != 1 || hHide.visibility[0] {
		t.Fatalf("Hide post-panic state = (hidden=%v entries=%d uiBusy=%d vis=%v), want true/0/0/[false]",
			wHide.hidden, len(wHide.pointers.entries), pHide.uiBusy, hHide.visibility)
	}

	// (b) Close() pointer cancel panic still finishes retiring every pointer,
	// removes window from p.windows/p.order, invokes Handler.Closed, sets destroyPending,
	// restores p.uiBusy == 0, and rethrows the first panic.
	pClose := &plat{windows: make(map[uintptr]*window)}
	hClose := &win32PointerSpyHandler{}
	cancelPanics := 0
	hClose.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			cancelPanics++
			if cancelPanics == 1 {
				panic("close_first_pointer_boom")
			}
			panic("close_second_pointer_boom")
		}
	}
	wClose := &window{p: pClose, h: hClose, hwnd: 0x4001, ready: true}
	pClose.windows[wClose.hwnd] = wClose
	pClose.order = []*window{wClose}
	seedActiveTouch(wClose, 21)
	seedActiveTouch(wClose, 22)
	var pvClose any
	func() {
		defer func() { pvClose = recover() }()
		wClose.Close()
	}()
	if pvClose != "close_first_pointer_boom" {
		t.Fatalf("Close panic = %v, want close_first_pointer_boom", pvClose)
	}
	if !wClose.closed || !wClose.destroyPending || hClose.closedCount != 1 ||
		len(wClose.pointers.entries) != 0 || len(hClose.pointers) != 4 ||
		len(pClose.windows) != 0 || len(pClose.order) != 0 || pClose.uiBusy != 0 {
		t.Fatalf("Close post-panic state = (closed=%v destroyPending=%v closedCnt=%d entries=%d events=%d wins=%d order=%d uiBusy=%d)",
			wClose.closed, wClose.destroyPending, hClose.closedCount, len(wClose.pointers.entries),
			len(hClose.pointers), len(pClose.windows), len(pClose.order), pClose.uiBusy)
	}

	// (c) External WM_DESTROY pointer cancel panic still completes retire, Handler.Closed,
	// completeNCDestroy, restores p.uiBusy == 0, and rethrows the first panic.
	pDestroy := &plat{windows: make(map[uintptr]*window)}
	hDestroy := &win32PointerSpyHandler{}
	hDestroy.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			panic("destroy_pointer_boom")
		}
	}
	wDestroy := &window{p: pDestroy, h: hDestroy, hwnd: 0x4002, ready: true}
	pDestroy.windows[wDestroy.hwnd] = wDestroy
	pDestroy.order = []*window{wDestroy}
	seedActiveTouch(wDestroy, 31)
	var pvDestroy any
	func() {
		defer func() { pvDestroy = recover() }()
		_ = wDestroy.handle(wmDestroy, 0, 0)
	}()
	if pvDestroy != "destroy_pointer_boom" {
		t.Fatalf("WM_DESTROY panic = %v, want destroy_pointer_boom", pvDestroy)
	}
	if !wDestroy.closed || !wDestroy.destroyed || hDestroy.closedCount != 1 ||
		len(wDestroy.pointers.entries) != 0 || len(pDestroy.windows) != 0 ||
		len(pDestroy.order) != 0 || pDestroy.uiBusy != 0 {
		t.Fatalf("WM_DESTROY post-panic state = (closed=%v destroyed=%v closedCnt=%d entries=%d wins=%d order=%d uiBusy=%d)",
			wDestroy.closed, wDestroy.destroyed, hDestroy.closedCount, len(wDestroy.pointers.entries),
			len(pDestroy.windows), len(pDestroy.order), pDestroy.uiBusy)
	}

	// (d) Hide() pre-hide pointer cancel panic still completes leaveExternalDrag,
	// ShowWindow(swHide), w.hidden=true, VisibilityChanged(false), uiBusy==0, and rethrows first panic.
	pPrePtr := &plat{windows: make(map[uintptr]*window)}
	hPrePtr := &win32PointerSpyHandler{}
	hPrePtr.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel {
			panic("hide_pre_pointer_boom")
		}
	}
	wPrePtr := &window{p: pPrePtr, h: hPrePtr, ready: true}
	wPrePtr.drop = &dropTargetState{w: wPrePtr, active: true}
	seedActiveTouch(wPrePtr, 41)
	var pvPrePtr any
	func() {
		defer func() { pvPrePtr = recover() }()
		wPrePtr.Hide()
	}()
	if pvPrePtr != "hide_pre_pointer_boom" {
		t.Fatalf("Hide pre-pointer panic = %v, want hide_pre_pointer_boom", pvPrePtr)
	}
	if !wPrePtr.hidden || len(wPrePtr.pointers.entries) != 0 || len(hPrePtr.dragEvents) != 1 ||
		pPrePtr.uiBusy != 0 || len(hPrePtr.visibility) != 1 || hPrePtr.visibility[0] {
		t.Fatalf("Hide pre-pointer post-panic state = (hidden=%v entries=%d drags=%d uiBusy=%d vis=%v)",
			wPrePtr.hidden, len(wPrePtr.pointers.entries), len(hPrePtr.dragEvents), pPrePtr.uiBusy, hPrePtr.visibility)
	}

	// (e) Hide() pre-hide external drag leave panic still completes ShowWindow(swHide),
	// w.hidden=true, VisibilityChanged(false), uiBusy==0, and rethrows first panic.
	pPreDrag := &plat{windows: make(map[uintptr]*window)}
	hPreDrag := &win32PointerSpyHandler{}
	hPreDrag.onDrag = func(e platform.ExternalDragEvent) {
		if e.Kind == platform.ExternalDragLeave {
			panic("hide_pre_drag_boom")
		}
	}
	wPreDrag := &window{p: pPreDrag, h: hPreDrag, ready: true}
	wPreDrag.drop = &dropTargetState{w: wPreDrag, active: true}
	var pvPreDrag any
	func() {
		defer func() { pvPreDrag = recover() }()
		wPreDrag.Hide()
	}()
	if pvPreDrag != "hide_pre_drag_boom" {
		t.Fatalf("Hide pre-drag panic = %v, want hide_pre_drag_boom", pvPreDrag)
	}
	if !wPreDrag.hidden || pPreDrag.uiBusy != 0 || len(hPreDrag.visibility) != 1 || hPreDrag.visibility[0] {
		t.Fatalf("Hide pre-drag post-panic state = (hidden=%v uiBusy=%d vis=%v)",
			wPreDrag.hidden, pPreDrag.uiBusy, hPreDrag.visibility)
	}
}

type win32FullScreenPanicHandler struct {
	win32PointerSpyHandler
	onStateChanged    func()
	onTitleBarChanged func()
}

func (h *win32FullScreenPanicHandler) StateChanged() {
	h.stateChanges++
	if h.onStateChanged != nil {
		h.onStateChanged()
	}
}

func (h *win32FullScreenPanicHandler) TitleBarChanged() {
	h.titleBarChanges++
	if h.onTitleBarChanged != nil {
		h.onTitleBarChanged()
	}
}

func TestWin32FullScreenSyncAndDropLeavePanicRecovery(t *testing.T) {
	// (a) syncAfterFullScreenTransition isolates panics across StateChanged, Resized,
	// and TitleBarChanged, restores p.uiBusy == 0 via defer leaveUI(), invokes all
	// trailing notifications, and rethrows the first panic.
	fullScreenCases := []struct {
		name           string
		panicState     string
		panicResized   string
		panicTitleBar  string
		wantFirstPanic string
	}{
		{
			name:           "state_changed_panic",
			panicState:     "fs_state_changed_boom",
			wantFirstPanic: "fs_state_changed_boom",
		},
		{
			name:           "resized_panic",
			panicResized:   "fs_resized_boom",
			wantFirstPanic: "fs_resized_boom",
		},
		{
			name:           "titlebar_panic",
			panicTitleBar:  "fs_titlebar_boom",
			wantFirstPanic: "fs_titlebar_boom",
		},
		{
			name:           "state_and_resized_both_panic_keep_first",
			panicState:     "fs_first_state_boom",
			panicResized:   "fs_second_resized_boom",
			panicTitleBar:  "fs_third_titlebar_boom",
			wantFirstPanic: "fs_first_state_boom",
		},
	}
	for _, tc := range fullScreenCases {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{windows: make(map[uintptr]*window)}
			h := &win32FullScreenPanicHandler{}
			if tc.panicState != "" {
				msg := tc.panicState
				h.onStateChanged = func() { panic(msg) }
			}
			if tc.panicResized != "" {
				msg := tc.panicResized
				h.onResized = func() { panic(msg) }
			}
			if tc.panicTitleBar != "" {
				msg := tc.panicTitleBar
				h.onTitleBarChanged = func() { panic(msg) }
			}
			w := &window{
				p:              p,
				h:              h,
				ready:          true,
				dpi:            96,
				titleBarHeight: 36,
				reportedState:  platform.WindowStateFullScreen,
				reported:       [3]float32{999, 999, 1},
				geomPhase:      win32PhaseIdle,
			}
			var pvFS any
			func() {
				defer func() { pvFS = recover() }()
				w.syncAfterFullScreenTransition(true)
			}()
			if pvFS != tc.wantFirstPanic {
				t.Fatalf("syncAfterFullScreenTransition panic = %v, want %v", pvFS, tc.wantFirstPanic)
			}
			if p.uiBusy != 0 || h.stateChanges != 1 || len(h.resized) != 1 || h.titleBarChanges != 1 {
				t.Fatalf("syncAfterFullScreenTransition post-panic state = (uiBusy=%d state=%d resized=%d titleBar=%d), want 0/1/1/1",
					p.uiBusy, h.stateChanges, len(h.resized), h.titleBarChanges)
			}
		})
	}

	// (b) dropTargetState.leaveWithClosed invokes IDropTargetHelper::DragLeave on unwind
	// when st.helper stays live through an ExternalDragLeave panic, and skips calling it
	// (preventing COM UAF) when the callback re-entrantly closes/releases st.helper.
	t.Run("drop_leave_invokes_live_helper_on_panic", func(t *testing.T) {
		origLeave := dropTargetHelperLeaveFn
		defer func() { dropTargetHelperLeaveFn = origLeave }()
		var helperCalls []comObject
		dropTargetHelperLeaveFn = func(h comObject) {
			helperCalls = append(helperCalls, h)
		}

		pDrop := &plat{windows: make(map[uintptr]*window)}
		hDrop := &win32PointerSpyHandler{}
		hDrop.onDrag = func(e platform.ExternalDragEvent) {
			if e.Kind == platform.ExternalDragLeave {
				panic("drop_leave_boom")
			}
		}
		wDrop := &window{p: pDrop, h: hDrop, ready: true}
		const fakeHelper comObject = 0x1234
		st := &dropTargetState{w: wDrop, active: true, helper: fakeHelper}
		var pvDrop any
		func() {
			defer func() { pvDrop = recover() }()
			st.leaveWithClosed(false)
		}()
		if pvDrop != "drop_leave_boom" {
			t.Fatalf("leaveWithClosed panic = %v, want drop_leave_boom", pvDrop)
		}
		if st.active || pDrop.uiBusy != 0 {
			t.Fatalf("leaveWithClosed post-panic state = (active=%v uiBusy=%d), want false/0", st.active, pDrop.uiBusy)
		}
		if len(helperCalls) != 1 || helperCalls[0] != fakeHelper {
			t.Fatalf("dropTargetHelperLeaveFn calls = %v, want [%#x]", helperCalls, fakeHelper)
		}
	})

	t.Run("drop_leave_skips_released_helper_on_reentrant_close", func(t *testing.T) {
		origLeave := dropTargetHelperLeaveFn
		defer func() { dropTargetHelperLeaveFn = origLeave }()
		helperCalls := 0
		dropTargetHelperLeaveFn = func(comObject) {
			helperCalls++
		}

		pDrop := &plat{windows: make(map[uintptr]*window)}
		hDrop := &win32PointerSpyHandler{}
		wDrop := &window{p: pDrop, h: hDrop, ready: true}
		st := &dropTargetState{w: wDrop, active: true, helper: 0x5678}
		hDrop.onDrag = func(e platform.ExternalDragEvent) {
			if e.Kind == platform.ExternalDragLeave {
				// Simulate re-entrant Close() -> revokeDropTarget() -> dropTargetRelease()
				// releasing and clearing st.helper before unwinding.
				st.helper = 0
				panic("drop_leave_reentrant_close_boom")
			}
		}
		var pvDrop any
		func() {
			defer func() { pvDrop = recover() }()
			st.leaveWithClosed(false)
		}()
		if pvDrop != "drop_leave_reentrant_close_boom" {
			t.Fatalf("leaveWithClosed re-entrant close panic = %v, want drop_leave_reentrant_close_boom", pvDrop)
		}
		if st.active || pDrop.uiBusy != 0 || helperCalls != 0 {
			t.Fatalf("re-entrant close post-panic state = (active=%v uiBusy=%d helperCalls=%d), want false/0/0",
				st.active, pDrop.uiBusy, helperCalls)
		}
	})
}
