//go:build windows

package win32

import (
	"context"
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
			if _, err := p.NewWindow(tc.opts, validHandler); err == nil {
				t.Fatalf("NewWindow(%+v) succeeded, want validation error", tc.opts)
			}
		})
	}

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
	p := &plat{running: true, windows: make(map[uintptr]*window)}
	root := &window{p: p, modalBlocked: true}
	m1 := &window{p: p, modality: platform.WindowModalityWindow, modalBlocked: true}
	m2 := &window{p: p, modality: platform.WindowModalityWindow}
	m1.attachToParentModel(root)
	m2.attachToParentModel(m1)
	p.order = []*window{root, m1, m2}

	if got := root.modalBounceTarget(); got != m2 {
		t.Fatalf("nested window-modal bounce = %p, want m2=%p", got, m2)
	}
	m2.hidden = true
	if got := root.modalBounceTarget(); got != m1 {
		t.Fatalf("hidden leaf fallback = %p, want m1=%p", got, m1)
	}

	m2.hidden = false
	appModal := &window{p: p, modality: platform.WindowModalityApplication, modalBlocked: true}
	appChild := &window{p: p, modality: platform.WindowModalityWindow}
	appChild.attachToParentModel(appModal)
	p.order = append(p.order, appModal, appChild)

	if got := root.modalBounceTarget(); got != appChild {
		t.Fatalf("app-modal + window-modal bounce = %p, want appChild=%p", got, appChild)
	}
	appChild.closed = true
	appModal.modalBlocked = false
	if got := root.modalBounceTarget(); got != appModal {
		t.Fatalf("closed appChild fallback = %p, want appModal=%p", got, appModal)
	}
}
