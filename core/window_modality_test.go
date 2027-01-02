package core

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowKindAndModalityStrings(t *testing.T) {
	t.Parallel()
	kindCases := []struct {
		k    WindowKind
		want string
	}{
		{WindowKindRegular, "regular"},
		{WindowKindDialog, "dialog"},
		{WindowKindUtility, "utility"},
		{WindowKind(99), "WindowKind(99)"},
	}
	for _, tc := range kindCases {
		if got := tc.k.String(); got != tc.want {
			t.Errorf("WindowKind(%d).String() = %q, want %q", tc.k, got, tc.want)
		}
	}
	modalCases := []struct {
		m    WindowModality
		want string
	}{
		{WindowModalityNone, "none"},
		{WindowModalityWindow, "window"},
		{WindowModalityApplication, "application"},
		{WindowModality(77), "WindowModality(77)"},
	}
	for _, tc := range modalCases {
		if got := tc.m.String(); got != tc.want {
			t.Errorf("WindowModality(%d).String() = %q, want %q", tc.m, got, tc.want)
		}
	}
}

func TestOpenWindowParentKindModalValidation(t *testing.T) {
	t.Run("validation_order_without_host", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		onErrCount := 0
		app.OnError(func(error) { onErrCount++ })

		foreignApp := NewApp()
		defer foreignApp.closeApp()
		foreignHC := newHeadlessCore(corebridge.HeadlessConfig{App: foreignApp, Root: Div()})
		defer foreignHC.Close()

		// Invalid Parent is checked before host == nil.
		if w, err := app.OpenWindow(WindowOptions{Parent: foreignHC.win, Kind: WindowKind(255)}, Div()); w != nil || !errors.Is(err, errInvalidWindowParent) || !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("foreign parent without host = (%v, %v), want errInvalidWindowParent", w, err)
		}
		// host == nil is checked before Kind/Modal validation.
		if w, err := app.OpenWindow(WindowOptions{Kind: WindowKind(255), Modal: WindowModality(255)}, Div()); w != nil || !errors.Is(err, errRealHostNotRunning) {
			t.Fatalf("invalid kind without host = (%v, %v), want errRealHostNotRunning", w, err)
		}
		if onErrCount != 0 {
			t.Fatalf("OpenWindow validation reported %d App.OnError calls, want 0", onErrCount)
		}
	})

	t.Run("validation_order_with_running_host", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		onErrCount := 0
		app.OnError(func(error) { onErrCount++ })

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			if w, err := a.OpenWindow(WindowOptions{Kind: WindowKind(255), Modal: WindowModalityWindow}, Div()); w != nil || !errors.Is(err, errInvalidWindowKind) || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("invalid kind = (%v, %v), want errInvalidWindowKind", w, err)
			}
			if w, err := a.OpenWindow(WindowOptions{Kind: WindowKindDialog, Modal: WindowModality(255)}, Div()); w != nil || !errors.Is(err, errInvalidWindowModality) || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("invalid modality = (%v, %v), want errInvalidWindowModality", w, err)
			}
			if w, err := a.OpenWindow(WindowOptions{Kind: WindowKindDialog, Modal: WindowModalityWindow}, Div()); w != nil || !errors.Is(err, errWindowModalRequiresParent) || !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("window modal without parent = (%v, %v), want errWindowModalRequiresParent", w, err)
			}
			parent, err := a.OpenWindow(WindowOptions{Title: "Parent", Hidden: true}, Div())
			if err != nil {
				t.Fatalf("open parent: %v", err)
			}
			child, err := a.OpenWindow(WindowOptions{
				Title:  "Child",
				Parent: parent,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open child under hidden parent: %v", err)
			}
			if child.Visible() || child.meta.modalFlags&winModalHiddenByParent == 0 {
				t.Fatalf("child under hidden parent should inherit hidden: visible=%v flags=%v", child.Visible(), child.meta.modalFlags)
			}
			if child.Parent() != parent || child.Kind() != WindowKindDialog || child.Modal() != WindowModalityWindow {
				t.Fatalf("child metadata mismatch: parent=%v kind=%v modal=%v", child.Parent(), child.Kind(), child.Modal())
			}
			if got := parent.Children(); !slices.Equal(got, []*Window{child}) {
				t.Fatalf("parent.Children() = %v, want [%v]", got, child)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if onErrCount != 0 {
			t.Fatalf("OpenWindow validation reported %d App.OnError calls, want 0", onErrCount)
		}
	})
}

func TestHeadlessParentKindModalValidation(t *testing.T) {
	t.Run("invalid_options_panic_without_side_effects", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		parentHC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer parentHC.Close()

		otherApp := NewApp()
		defer otherApp.closeApp()
		otherHC := newHeadlessCore(corebridge.HeadlessConfig{App: otherApp, Root: Div()})
		defer otherHC.Close()

		closedHC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		closedHC.Close()

		var typedNil *Window
		cases := []struct {
			name string
			cfg  corebridge.HeadlessConfig
		}{
			{name: "non_window_parent", cfg: corebridge.HeadlessConfig{App: app, Parent: "bad"}},
			{name: "typed_nil_parent", cfg: corebridge.HeadlessConfig{App: app, Parent: typedNil}},
			{name: "parent_without_app", cfg: corebridge.HeadlessConfig{Parent: parentHC.win}},
			{name: "foreign_parent", cfg: corebridge.HeadlessConfig{App: app, Parent: otherHC.win}},
			{name: "closed_parent", cfg: corebridge.HeadlessConfig{App: app, Parent: closedHC.win}},
			{name: "invalid_kind", cfg: corebridge.HeadlessConfig{App: app, Kind: 99}},
			{name: "invalid_modal", cfg: corebridge.HeadlessConfig{App: app, Modal: 99}},
			{name: "window_modal_without_parent", cfg: corebridge.HeadlessConfig{App: app, Modal: uint8(WindowModalityWindow)}},
		}
		beforeLen := len(app.windows)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var panicked bool
				func() {
					defer func() {
						if recover() != nil {
							panicked = true
						}
					}()
					_ = newHeadlessCore(tc.cfg)
				}()
				if !panicked {
					t.Fatalf("case %s expected panic", tc.name)
				}
				if len(app.windows) != beforeLen {
					t.Fatalf("case %s mutated app.windows len %d -> %d", tc.name, beforeLen, len(app.windows))
				}
			})
		}
	})

	t.Run("hidden_parent_inheritance_and_birth_blocked_active_sync", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		parentHC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer parentHC.Close()
		parentHC.win.Hide()

		var childEnvActive bool
		childHC := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Parent: parentHC.win,
			Root: Func(func(cx *Cx) Element {
				childEnvActive = cx.WindowActive()
				return Div()
			}),
		})
		defer childHC.Close()
		if childHC.win.Visible() || childHC.win.Active() || childEnvActive || childHC.win.meta.modalFlags&winModalHiddenByParent == 0 {
			t.Fatalf("hidden parent child mismatch: vis=%v active=%v envActive=%v flags=%v",
				childHC.win.Visible(), childHC.win.Active(), childEnvActive, childHC.win.meta.modalFlags)
		}

		// New top-level window born while an application-modal window is open starts inactive.
		appModalHC := newHeadlessCore(corebridge.HeadlessConfig{
			App:   app,
			Kind:  uint8(WindowKindDialog),
			Modal: uint8(WindowModalityApplication),
			Root:  Div(),
		})
		defer appModalHC.Close()

		var bornEnvActive bool
		bornHC := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				bornEnvActive = cx.WindowActive()
				return Div()
			}),
		})
		defer bornHC.Close()
		if !bornHC.Blocked() || bornHC.win.Active() || bornEnvActive {
			t.Fatalf("window born under app modal mismatch: blocked=%v active=%v envActive=%v",
				bornHC.Blocked(), bornHC.win.Active(), bornEnvActive)
		}

		// Minimized headless window: Activate enqueues headlessReqRestore when unblocked,
		// and refuses to enqueue restore when blocked.
		minHC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer minHC.Close()
		minHC.win.setHeadlessWindowState(WindowStateMinimized)
		minHC.win.meta.geometry.headlessReqs = nil
		minHC.win.Activate() // blocked by appModalHC
		if len(minHC.win.meta.geometry.headlessReqs) != 0 {
			t.Fatalf("blocked minimized headless Activate enqueued restore reqs: %v", minHC.win.meta.geometry.headlessReqs)
		}
		appModalHC.Close()
		minHC.win.Activate()
		if !slices.Contains(minHC.win.meta.geometry.headlessReqs, headlessReqRestore) {
			t.Fatalf("unblocked minimized headless Activate missing headlessReqRestore: %v", minHC.win.meta.geometry.headlessReqs)
		}
	})
}

func TestWindowTopologyAccessors(t *testing.T) {
	var nilWin *Window
	if nilWin.Parent() != nil || nilWin.Children() != nil || nilWin.Kind() != WindowKindRegular || nilWin.Modal() != WindowModalityNone {
		t.Fatal("nil window accessors must return zero values")
	}

	app := NewApp()
	defer app.closeApp()

	rootHC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	defer rootHC.Close()
	c1HC := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Parent: rootHC.win,
		Kind:   uint8(WindowKindDialog),
		Modal:  uint8(WindowModalityWindow),
		Root:   Div(),
	})
	defer c1HC.Close()
	c2HC := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Parent: rootHC.win,
		Kind:   uint8(WindowKindUtility),
		Root:   Div(),
	})
	defer c2HC.Close()

	if c1HC.win.Parent() != rootHC.win || c1HC.win.Kind() != WindowKindDialog || c1HC.win.Modal() != WindowModalityWindow {
		t.Fatalf("c1 accessors mismatch: parent=%v kind=%v modal=%v", c1HC.win.Parent(), c1HC.win.Kind(), c1HC.win.Modal())
	}
	if c2HC.win.Parent() != rootHC.win || c2HC.win.Kind() != WindowKindUtility || c2HC.win.Modal() != WindowModalityNone {
		t.Fatalf("c2 accessors mismatch: parent=%v kind=%v modal=%v", c2HC.win.Parent(), c2HC.win.Kind(), c2HC.win.Modal())
	}

	children := rootHC.win.Children()
	if !slices.Equal(children, []*Window{c1HC.win, c2HC.win}) {
		t.Fatalf("root.Children() = %v, want [c1 c2]", children)
	}
	// Mutating the returned slice must not affect subsequent calls.
	children[0] = nil
	if got := rootHC.win.Children(); !slices.Equal(got, []*Window{c1HC.win, c2HC.win}) {
		t.Fatalf("Children() did not return defensive copy: %v", got)
	}

	c1HC.Close()
	if c1HC.win.Parent() != nil || c1HC.win.Children() != nil || c1HC.win.Kind() != WindowKindRegular || c1HC.win.Modal() != WindowModalityNone {
		t.Fatal("closed window accessors must return zero values")
	}
	if got := rootHC.win.Children(); !slices.Equal(got, []*Window{c2HC.win}) {
		t.Fatalf("root.Children() after closing c1 = %v, want [c2]", got)
	}
}

func TestModalForestStrictAncestorChain(t *testing.T) {
	t.Run("strict_ancestors_and_four_state_scope_matrix", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		winA := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winA.Close()
		winP := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
		defer winP.Close()
		winM := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winP.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winM.Close()
		winS := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
		defer winS.Close()
		winS1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winS.win, Root: Div()})
		defer winS1.Close()
		winB := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winB.Close()
		winUtil := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Kind: uint8(WindowKindUtility), Root: Div()})
		defer winUtil.Close()

		// A -> P -> M(Sheet): A gets DescendantNonSheet, P gets DirectSheetHost;
		// M, siblings S/S1, utility child, and independent root B are NOT blocked.
		if st := winA.win.modalBlock(); st.blocker != winM.win || st.platformBlockScope() != platform.ModalBlockDescendantNonSheet {
			t.Fatalf("winA modalBlock = (blocker=%v, scope=%v), want (winM, DescendantNonSheet)", st.blocker, st.platformBlockScope())
		}
		if st := winP.win.modalBlock(); st.blocker != winM.win || st.platformBlockScope() != platform.ModalBlockDirectSheetHost {
			t.Fatalf("winP modalBlock = (blocker=%v, scope=%v), want (winM, DirectSheetHost)", st.blocker, st.platformBlockScope())
		}
		for name, hc := range map[string]*headlessCore{
			"M": winM, "S": winS, "S1": winS1, "B": winB, "Utility": winUtil,
		} {
			if hc.Blocked() || hc.win.modalBlock().platformBlockScope() != platform.ModalBlockNone {
				t.Fatalf("%s unexpectedly blocked: %+v", name, hc.win.modalBlock())
			}
		}

		// Nested sheet P -> M(Sheet) -> M2(Sheet): both P and M stay DirectSheetHost.
		winM2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winM.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winM2.Close()
		if st := winP.win.modalBlock(); st.blocker != winM2.win || st.platformBlockScope() != platform.ModalBlockDirectSheetHost {
			t.Fatalf("nested sheet winP = (blocker=%v, scope=%v), want (winM2, DirectSheetHost)", st.blocker, st.platformBlockScope())
		}
		if st := winM.win.modalBlock(); st.blocker != winM2.win || st.platformBlockScope() != platform.ModalBlockDirectSheetHost {
			t.Fatalf("nested sheet winM = (blocker=%v, scope=%v), want (winM2, DirectSheetHost)", st.blocker, st.platformBlockScope())
		}
		winM2.Close()

		// Mixed descendant sheet: P -> M(Sheet) -> U(Utility, WindowModal)
		// turns both P and M into DescendantNonSheet (not DirectSheetHost).
		winUtilModal := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winM.win, Kind: uint8(WindowKindUtility), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winUtilModal.Close()
		if st := winM.win.modalBlock(); st.blocker != winUtilModal.win || st.platformBlockScope() != platform.ModalBlockDescendantNonSheet {
			t.Fatalf("mixed utility modal on M = (blocker=%v, scope=%v), want (winUtilModal, DescendantNonSheet)", st.blocker, st.platformBlockScope())
		}
		if st := winP.win.modalBlock(); st.blocker != winUtilModal.win || st.platformBlockScope() != platform.ModalBlockDescendantNonSheet {
			t.Fatalf("mixed utility modal on P = (blocker=%v, scope=%v), want (winUtilModal, DescendantNonSheet)", st.blocker, st.platformBlockScope())
		}
		winUtilModal.Close()

		// Descendant non-sheet file panel: R -> {M(Sheet), P(None) -> fp(P)}.
		winR := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winR.Close()
		winR.HoldFileDialogs(true)
		winRSheet := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winR.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winRSheet.Close()
		winRPlain := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winR.win, Root: Div()})
		defer winRPlain.Close()
		if got := winR.win.modalBlock().platformBlockScope(); got != platform.ModalBlockDirectSheetHost {
			t.Fatalf("winR before plain child file panel scope = %v, want DirectSheetHost", got)
		}
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: winRPlain.win}, func([]FileHandle, error) {})
		if got := winRPlain.win.modalBlock().platformBlockScope(); got != platform.ModalBlockDirectSheetHost {
			t.Fatalf("winRPlain own file panel scope = %v, want DirectSheetHost", got)
		}
		if got := winR.win.modalBlock().platformBlockScope(); got != platform.ModalBlockDescendantNonSheet {
			t.Fatalf("winR with descendant non-sheet file panel scope = %v, want DescendantNonSheet", got)
		}
		winR.PendingFileDialogs()[0].CompleteNativeClose()

		// External application-modal overrides DirectSheetHost and DescendantNonSheet.
		winQ := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer winQ.Close()
		for name, hc := range map[string]*headlessCore{
			"A": winA, "P": winP, "M": winM, "B": winB, "Utility": winUtil,
		} {
			if st := hc.win.modalBlock(); st.blocker != winQ.win || st.platformBlockScope() != platform.ModalBlockAppExternal {
				t.Fatalf("%s under AppModal = (blocker=%v, scope=%v), want (winQ, AppExternal)", name, st.blocker, st.platformBlockScope())
			}
		}
		if winQ.Blocked() {
			t.Fatal("active AppModal itself must not be blocked")
		}
	})
}

func TestHiddenModalAncestorSemantics(t *testing.T) {
	app := NewApp()
	defer app.closeApp()

	// Chain 1: A(hidden) -> M1(Window, vis) -> M2(Window, vis) => M2 has hidden modal ancestor, does not block M1.
	winA := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
	defer winA.Close()
	winM1 := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Parent: winA.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer winM1.Close()
	winM2 := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Parent: winM1.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer winM2.Close()

	// Directly hide A while leaving M1 and M2 visible to isolate hasHiddenModalAncestor semantics.
	winA.win.hidden = true
	if !winM2.win.hasHiddenModalAncestor() {
		t.Fatal("M2 under hidden A via WindowModal M1 must report hasHiddenModalAncestor=true")
	}
	if winM1.Blocked() {
		t.Fatal("M1 must not be blocked by M2 when A is hidden along continuous WindowModal chain")
	}

	// Chain 2: A(hidden) -> P(None, vis) -> M(Window, vis) => visible non-modal P stops the walk, so M blocks P.
	winP := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
	defer winP.Close()
	winP.win.hidden = false
	winM := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Parent: winP.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer winM.Close()
	if winM.win.hasHiddenModalAncestor() {
		t.Fatal("visible non-modal parent P must stop upward hidden-modal-ancestor walk")
	}
	if !winP.Blocked() || winP.win.modalBlock().blocker != winM.win {
		t.Fatalf("P must be blocked by M despite hidden root A: blocked=%v st=%+v", winP.Blocked(), winP.win.modalBlock())
	}
}

func TestOpenWindowBidirectionalParentVisibilityAndRollback(t *testing.T) {
	t.Run("direction_a_parent_hides_during_open", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var log []string
		var parentFW, childFW *fakeModalScopeWindow
		var parent *Window
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
				log:            &log,
			}
			if opts.Title == "Parent" {
				parentFW = fw
			} else {
				childFW = fw
				// Parent becomes hidden during platform.NewWindow before child commits.
				parent.Hide()
			}
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var err error
			parent, err = a.OpenWindow(WindowOptions{Title: "Parent"}, Div())
			if err != nil {
				t.Fatalf("open parent: %v", err)
			}
			child, err := a.OpenWindow(WindowOptions{
				Title:  "Child",
				Parent: parent,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open child: %v", err)
			}
			if child.Visible() || child.meta.modalFlags&winModalHiddenByParent == 0 {
				t.Fatalf("child should settle hidden with parent-hidden flag: vis=%v flags=%v", child.Visible(), child.meta.modalFlags)
			}
			if childFW.hideCnt != 1 {
				t.Fatalf("child native Hide count = %d, want 1", childFW.hideCnt)
			}
			if len(parentFW.scopeCalls) != 0 {
				t.Fatalf("parent must not be transiently blocked during direction A hide: %v", parentFW.scopeCalls)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("direction_a_activated_in_window_added_skips_hide", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var childFW *fakeModalScopeWindow
		var parent *Window
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			if opts.Title == "Child" {
				childFW = fw
				parent.Hide()
			}
			return fw, nil
		}

		app := NewApp()
		var activated bool
		detach, err := corebridge.AppBridge(app).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "Child" {
					for _, cur := range app.windows {
						if cur != nil && cur.Title() == "Child" {
							activated = true
							cur.Activate()
							break
						}
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("attachAgentHook: %v", err)
		}
		defer detach()

		err = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var err error
			parent, err = a.OpenWindow(WindowOptions{Title: "Parent"}, Div())
			if err != nil {
				t.Fatalf("open parent: %v", err)
			}
			child, err := a.OpenWindow(WindowOptions{Title: "Child", Parent: parent}, Div())
			if err != nil {
				t.Fatalf("open child: %v", err)
			}
			if !activated || !child.Visible() || childFW.hideCnt != 0 {
				t.Fatalf("child activated in OnWindowAdded must stay visible without native Hide: activated=%v vis=%v hideCnt=%d",
					activated, child.Visible(), childFW.hideCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("direction_b_parent_shows_during_open_blocked_and_unblocked", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var log []string
		fws := map[string]*fakeModalScopeWindow{}
		var parent *Window
		var appRef *App
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
				log:            &log,
			}
			fws[opts.Title] = fw
			if opts.Title == "ChildFree" || opts.Title == "ChildCloseOnShow" {
				parent.Activate()
			}
			if opts.Title == "ChildBlocked" {
				// Parent unhides during NewWindow, and an external AppModal opens before ChildBlocked commits.
				parent.Activate()
				if _, qerr := appRef.OpenWindow(WindowOptions{
					Title: "AppModal", Kind: WindowKindDialog, Modal: WindowModalityApplication,
				}, Div()); qerr != nil {
					t.Errorf("open AppModal during ChildBlocked NewWindow: %v", qerr)
				}
			}
			if opts.Title == "ChildCloseOnShow" {
				fw.onActivate = func(f *fakeModalScopeWindow) {
					f.Close()
				}
			}
			return fw, nil
		}

		app := NewApp()
		appRef = app
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var err error
			parent, err = a.OpenWindow(WindowOptions{Title: "Parent", Hidden: true}, Div())
			if err != nil {
				t.Fatalf("open parent: %v", err)
			}
			// Unblocked direction B: calls Activate(), does NOT write platVisible=true until VisibilityChanged(true).
			childFree, err := a.OpenWindow(WindowOptions{Title: "ChildFree", Parent: parent}, Div())
			if err != nil {
				t.Fatalf("open ChildFree: %v", err)
			}
			fwFree := fws["ChildFree"]
			if !childFree.Visible() || fwFree.activateCnt != 1 || childFree.host.platVisible || fwFree.requestFrameCnt != 0 {
				t.Fatalf("direction B unblocked mismatch: vis=%v act=%d platVis=%v reqFrame=%d",
					childFree.Visible(), fwFree.activateCnt, childFree.host.platVisible, fwFree.requestFrameCnt)
			}
			fwFree.h.VisibilityChanged(true)
			if !childFree.host.platVisible || fwFree.requestFrameCnt == 0 {
				t.Fatalf("VisibilityChanged(true) must set platVisible and request first frame: platVis=%v reqFrame=%d",
					childFree.host.platVisible, fwFree.requestFrameCnt)
			}

			// Direction B closed during Activate() must return errWindowClosedDuringOpen cleanly without double rollback.
			parent.Hide()
			if w, err := a.OpenWindow(WindowOptions{Title: "ChildCloseOnShow", Parent: parent}, Div()); w != nil || !errors.Is(err, errWindowClosedDuringOpen) {
				t.Fatalf("direction B closed during show = (%v, %v), want errWindowClosedDuringOpen", w, err)
			}
			if fws["ChildCloseOnShow"].closeCnt != 1 {
				t.Fatalf("ChildCloseOnShow closeCnt = %d, want 1", fws["ChildCloseOnShow"].closeCnt)
			}

			// Blocked direction B (parent unhides and an AppModal opens during NewWindow):
			// uses ShowWithoutActivating(), never Activate(), and keeps platVisible=false (H2).
			parent.Hide()
			childBlocked, err := a.OpenWindow(WindowOptions{Title: "ChildBlocked", Parent: parent}, Div())
			if err != nil {
				t.Fatalf("open ChildBlocked: %v", err)
			}
			fwBlocked := fws["ChildBlocked"]
			if !childBlocked.Visible() || fwBlocked.showNoActCnt != 1 || fwBlocked.activateCnt != 0 || childBlocked.host.platVisible {
				t.Fatalf("direction B blocked mismatch: vis=%v showNoAct=%d act=%d platVis=%v",
					childBlocked.Visible(), fwBlocked.showNoActCnt, fwBlocked.activateCnt, childBlocked.host.platVisible)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("rollback_failed_open_preserves_live_utility_window", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		detach, err := corebridge.AppBridge(app).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "FailingPrimary" {
					panic("boom_in_window_added")
				}
			},
		})
		if err != nil {
			t.Fatalf("attachAgentHook: %v", err)
		}
		defer detach()

		err = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			util, err := a.OpenWindow(WindowOptions{Title: "SoloUtility", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open utility: %v", err)
			}
			var panicked any
			func() {
				defer func() { panicked = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Title: "FailingPrimary", Kind: WindowKindRegular}, Div())
			}()
			if panicked != "boom_in_window_added" {
				t.Fatalf("expected boom_in_window_added panic, got %v", panicked)
			}
			if util.Closed() {
				t.Fatal("rollbackFailedOpen of FailingPrimary must NOT close surviving Utility window")
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestModalForestConcurrentBranchesAndNesting(t *testing.T) {
	t.Run("dual_branches_and_three_level_nesting", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		winA := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winA.Close()
		winP1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
		defer winP1.Close()
		winM1 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winP1.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winM1.Close()
		winM2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winM1.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winM2.Close()
		winP2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
		defer winP2.Close()
		winN := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: winP2.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer winN.Close()

		if !winA.Blocked() || !winP1.Blocked() || !winM1.Blocked() || !winP2.Blocked() || winM2.Blocked() || winN.Blocked() {
			t.Fatalf("blocked states unexpected: A=%v P1=%v M1=%v M2=%v P2=%v N=%v",
				winA.Blocked(), winP1.Blocked(), winM1.Blocked(), winM2.Blocked(), winP2.Blocked(), winN.Blocked())
		}

		// Close M2: M1 unblocks and regains active; A and P1 stay blocked by M1/N.
		winM2.Close()
		if winM1.Blocked() || !winM1.win.Active() || !winP1.Blocked() || !winA.Blocked() {
			t.Fatalf("after closing M2: M1(blk=%v,act=%v) P1(blk=%v) A(blk=%v)",
				winM1.Blocked(), winM1.win.Active(), winP1.Blocked(), winA.Blocked())
		}

		// Close M1: P1 unblocks and regains active; A remains blocked by branch 2 modal N.
		winM1.Close()
		if winP1.Blocked() || !winP1.win.Active() || !winA.Blocked() {
			t.Fatalf("after closing M1: P1(blk=%v,act=%v) A(blk=%v)", winP1.Blocked(), winP1.win.Active(), winA.Blocked())
		}

		// Close N: P2 regains active, A unblocks.
		winN.Close()
		if winA.Blocked() || winP2.Blocked() || !winP2.win.Active() {
			t.Fatalf("after closing N: A(blk=%v) P2(blk=%v,act=%v)", winA.Blocked(), winP2.Blocked(), winP2.win.Active())
		}
	})

	t.Run("dual_app_modal_no_deadlock_and_hidden_modal_no_restore", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		root := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer root.Close()
		q1 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer q1.Close()
		q2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer q2.Close()

		// Latest AppModal q2 blocks q1 and root, and is never blocked itself.
		if !q1.Blocked() || !root.Blocked() || q2.Blocked() {
			t.Fatalf("dual AppModal deadlock check: root=%v q1=%v q2=%v", root.Blocked(), q1.Blocked(), q2.Blocked())
		}
		q2.Close()
		if q1.Blocked() || !root.Blocked() {
			t.Fatalf("after closing q2: q1=%v root=%v", q1.Blocked(), root.Blocked())
		}
		q1.Close()
		if root.Blocked() {
			t.Fatal("root should unblock after both AppModals close")
		}

		// Hidden modal closing must NOT capture restoreParent and steal focus from another window.
		other := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer other.Close()
		hiddenModal := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: root.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		hiddenModal.win.Hide()
		root.SetWindowActive(false)
		other.SetWindowActive(true)
		hiddenModal.Close()
		if root.win.Active() {
			t.Fatal("closing a hidden modal must not activate parent")
		}
	})

	t.Run("on_closed_opening_chained_modal_does_not_activate_parent", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m1, err := a.OpenWindow(WindowOptions{
				Title:  "M1",
				Parent: p,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
				OnClosed: func() {
					_, err := a.OpenWindow(WindowOptions{
						Title:  "M2",
						Parent: p,
						Kind:   WindowKindDialog,
						Modal:  WindowModalityWindow,
					}, Div())
					if err != nil {
						t.Errorf("open chained M2: %v", err)
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open M1: %v", err)
			}
			actBefore := fws["P"].activateCnt
			m1.Close()
			if fws["P"].activateCnt != actBefore {
				t.Fatalf("P was activated (%d -> %d) despite chained M2 opened in M1.OnClosed", actBefore, fws["P"].activateCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestModalBlockInterruptAndAllInputChannels(t *testing.T) {
	t.Run("headless_overlay_dismiss_all_channels_blocked_and_primary_bounce", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		overlayOpen := NewState(true)
		dismissed := 0
		clicks := 0
		keys := 0
		wheels := 0
		drops := 0
		textState := NewTextFieldState("hello")

		anchorRef := NewRef()
		root := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if overlayOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						AnchorRef:             anchorRef,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							dismissed++
							overlayOpen.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(80).Height(40).Build())
						},
					})
				}
				return Column(
					Div().ID("target").Ref(anchorRef).
						Style(NewStyle().Width(100).Height(60).Build()).
						OnClick(func(*Cx) { clicks++ }).
						OnKeyDown(func(*Cx, KeyEvent) bool { keys++; return true }).
						OnWheel(func(*Cx, WheelEvent) bool { wheels++; return true }).
						OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
							drops++
							return true
						}),
					EditableText(EditableTextSpec{
						State: textState,
					}).ID("field").Style(NewStyle().Width(100).Height(30).Build()),
					ov,
				)
			}),
		})
		defer root.Close()
		fieldID, err := root.win.pipeline.tree.lookupByID("field")
		if err != nil {
			t.Fatalf("lookup field: %v", err)
		}
		root.Focus(uint64(fieldID))
		root.Frame()

		// Opening a modal child must synchronously dismiss the non-modal overlay and deactivate root.
		modal := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Parent: root.win,
			Kind:   uint8(WindowKindDialog),
			Modal:  uint8(WindowModalityWindow),
			Root:   Div(),
		})
		defer modal.Close()
		if dismissed != 1 {
			t.Fatalf("overlay dismiss count on modal block = %d, want 1", dismissed)
		}
		if root.win.canAcceptControlledIMEInput() || root.win.isLiveForExitCommitRead() {
			t.Fatal("blocked window must reject controlled IME input and exit-commit read")
		}

		// Secondary touch (Primary: false) must NOT bounce focus to modal.
		modal.SetWindowActive(false)
		root.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerTouch,
			PointerID: 2,
			Primary:   false,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		if modal.win.Active() {
			t.Fatal("non-primary touch down on blocked window must not bounce modal focus")
		}

		// Primary pointer down on inactive blocked headless window MUST bounce to modal without leaking click.
		root.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		root.win.sendPointer(PointerEvent{
			Phase:     PointerUp,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Primary:   true,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		if !modal.win.Active() || clicks != 0 {
			t.Fatalf("primary click on blocked root: modal.Active=%v clicks=%d, want true/0", modal.win.Active(), clicks)
		}

		// Key, text, wheel, external drag-in, external drag-out must all be rejected.
		root.win.sendKey(KeyEvent{Key: KeySpace})
		root.win.sendText("x")
		root.win.sendWheel(WheelEvent{Position: Point{X: 10, Y: 10}, Delta: Point{Y: 12}})
		if op := root.win.deliverExternalDrag(platform.ExternalDragEvent{
			Kind: platform.ExternalDragDrop, X: 10, Y: 10, Formats: platform.ClipboardText,
		}); op != platform.DragNone {
			t.Fatalf("external drop on blocked window = %v, want DragNone", op)
		}
		if _, _, err := root.TriggerExternalDragNode(uint64(fieldID), uint8(DropCopy)); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("TriggerExternalDragNode on blocked window err = %v, want ErrUnavailable", err)
		}
		if keys != 0 || wheels != 0 || drops != 0 || textState.PeekText() != "hello" {
			t.Fatalf("blocked window leaked input: keys=%d wheels=%d drops=%d text=%q", keys, wheels, drops, textState.PeekText())
		}
	})

	t.Run("real_window_overlay_dismiss_and_single_attention_for_app_modal_with_file_panel", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		overlayOpen := NewState(true)
		dismissed := 0
		anchorRef := NewRef()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			winB, err := a.OpenWindow(WindowOptions{
				Title: "B", Width: 200, Height: 120,
			}, Func(func(cx *Cx) Element {
				var ov Element
				if overlayOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						AnchorRef:             anchorRef,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							dismissed++
							overlayOpen.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(40).Build())
						},
					})
				}
				return Column(Div().Ref(anchorRef).Style(NewStyle().Width(200).Height(120).Build()), ov)
			}))
			if err != nil {
				t.Fatalf("open B: %v", err)
			}
			fws["B"].h.Frame(platform.FrameInfo{})
			fws["B"].h.FocusChanged(true)

			winM, err := a.OpenWindow(WindowOptions{
				Title: "M", Kind: WindowKindDialog, Modal: WindowModalityApplication,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			if dismissed != 1 {
				t.Fatalf("real window overlay dismiss on modal block = %d, want 1", dismissed)
			}

			// Attach a held file panel on M (so M itself is also blocked by fp(M)),
			// then primary-click B: total ModalAttention across all windows MUST be exactly 1.
			a.ensureFileDialogStub().hold = true
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: winM}, func([]FileHandle, error) {})
			winB.sendPointer(PointerEvent{
				Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
				Primary: true, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10},
			})
			totalAttention := fws["B"].attentionCnt + fws["M"].attentionCnt
			if totalAttention != 1 {
				t.Fatalf("total ModalAttention for click on B under M+fp(M) = %d (B=%d, M=%d), want 1",
					totalAttention, fws["B"].attentionCnt, fws["M"].attentionCnt)
			}
			if fws["M"].activateCnt < 1 {
				t.Fatalf("expected M native Activate to bring M+fp(M) forward, got %d", fws["M"].activateCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestModalActivateAndFocusBounce(t *testing.T) {
	t.Run("blocked_activate_and_headless_set_active_guards", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		winP := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winP.Close()
		winP.win.Hide()
		winQ := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer winQ.Close()
		winQ.SetWindowActive(false)

		// Blocked Activate must NOT unhide P and must redirect to Q.
		winP.win.Activate()
		if winP.win.Visible() || !winQ.win.Active() {
			t.Fatalf("blocked Activate mismatch: P.Visible=%v Q.Active=%v, want false/true", winP.win.Visible(), winQ.win.Active())
		}

		// Headless.SetWindowActive(true) on blocked window bounces without activating P,
		// and still enforces checkWindowStateWriteAllowed during build phase.
		winQ.SetWindowActive(false)
		winP.SetWindowActive(true)
		if winP.win.Active() || !winQ.win.Active() {
			t.Fatalf("blocked SetWindowActive mismatch: P.Active=%v Q.Active=%v", winP.win.Active(), winQ.win.Active())
		}
		app.phase = phaseBuild
		var panicked bool
		func() {
			defer func() {
				app.phase = phaseIdle
				if recover() != nil {
					panicked = true
				}
			}()
			winP.SetWindowActive(true)
		}()
		if !panicked {
			t.Fatal("blocked SetWindowActive(true) must still enforce checkWindowStateWriteAllowed")
		}
	})

	t.Run("real_focus_changed_respects_can_run_modal_bounce", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			_, err = a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}

			// While inPlatformSync is true, FocusChanged(true) refuses active and skips bounce.
			p.ime.sync.inPlatformSync = true
			actBefore := fws["M"].activateCnt
			fws["P"].h.FocusChanged(true)
			p.ime.sync.inPlatformSync = false
			if p.Active() || fws["M"].activateCnt != actBefore {
				t.Fatalf("busy FocusChanged(true) mismatch: p.Active=%v M.act=%d->%d", p.Active(), actBefore, fws["M"].activateCnt)
			}

			// When idle, FocusChanged(true) bounces to M without attention beep.
			fws["P"].h.FocusChanged(true)
			if p.Active() || fws["M"].activateCnt != actBefore+1 || fws["M"].attentionCnt != 0 {
				t.Fatalf("idle FocusChanged(true) bounce mismatch: p.Active=%v M.act=%d->%d att=%d",
					p.Active(), actBefore, fws["M"].activateCnt, fws["M"].attentionCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("activate_then_hide_and_reversals", func(t *testing.T) {
		// Case 1: activate_then_hide (inside OnShow / IME reversal).
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Title: "W", Hidden: true}, Div())
			if err != nil {
				t.Fatalf("open W: %v", err)
			}
			var onChildDismiss func()
			childOvOpen := NewState(true)
			child, err := a.OpenWindow(WindowOptions{Title: "C", Parent: w}, Func(func(cx *Cx) Element {
				var ov Element
				if childOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							childOvOpen.Set(false)
							if onChildDismiss != nil {
								onChildDismiss()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			// Case 1a: initially hidden W (nativeHidden == true) undergoing nested Activate()->Hide()
			// elides redundant native Hide because declarative mirror already matches hidden state.
			w.ime.convergeDepth++
			w.Activate()
			w.Hide()
			w.ime.convergeDepth--
			w.flushNativeLifecycle()
			if w.Visible() || fws["W"].hideCnt != 0 || fws["W"].activateCnt != 0 || fws["W"].showNoActCnt != 0 || w.ime.pendingActivate || !w.ime.nativeHidden {
				t.Fatalf("hidden activate_then_hide mismatch: vis=%v hide=%d act=%d showNoAct=%d pendingAct=%v nativeHidden=%v",
					w.Visible(), fws["W"].hideCnt, fws["W"].activateCnt, fws["W"].showNoActCnt, w.ime.pendingActivate, w.ime.nativeHidden)
			}
			// Case 1b: visible W (nativeHidden == false) undergoing nested Activate()->Hide()
			// flushes exactly one native Hide and zero Activate.
			w.Activate()
			fws["W"].activateCnt = 0
			fws["W"].showNoActCnt = 0
			fws["W"].hideCnt = 0
			w.ime.convergeDepth++
			w.Activate()
			w.Hide()
			w.ime.convergeDepth--
			w.flushNativeLifecycle()
			if w.Visible() || fws["W"].hideCnt != 1 || fws["W"].activateCnt != 0 || fws["W"].showNoActCnt != 0 || w.ime.pendingActivate || !w.ime.nativeHidden {
				t.Fatalf("visible activate_then_hide mismatch: vis=%v hide=%d act=%d showNoAct=%d pendingAct=%v nativeHidden=%v",
					w.Visible(), fws["W"].hideCnt, fws["W"].activateCnt, fws["W"].showNoActCnt, w.ime.pendingActivate, w.ime.nativeHidden)
			}

			// Case 2: real_hide_reversed_by_activate_when_blocked_in_show under macOS pendingHide
			// (nativeHidden == true && platVisible == true while async VisibilityChanged(false) is in flight).
			w.Activate()
			fws["C"].h.Frame(platform.FrameInfo{})
			fws["C"].h.FocusChanged(true)
			fws["W"].activateCnt = 0
			fws["W"].showNoActCnt = 0
			fws["W"].hideCnt = 0
			fws["C"].showNoActCnt = 0
			fws["C"].activateCnt = 0
			w.ime.nativeHidden = true
			w.host.platVisible = true

			var openedQ *Window
			var reentered bool
			// Trigger reversal through a real W.Hide() when child C's overlay OnDismiss runs
			// inside hideSubtreeByParent(), re-entering W.Activate() and opening a single AppModal Q.
			onChildDismiss = func() {
				if reentered {
					return
				}
				reentered = true
				w.Activate()
				var qerr error
				openedQ, qerr = a.OpenWindow(WindowOptions{
					Title: "Q", Kind: WindowKindDialog, Modal: WindowModalityApplication,
				}, Div())
				if qerr != nil {
					t.Errorf("open Q during hide reversal: %v", qerr)
				}
			}
			w.Hide()
			onChildDismiss = nil

			if !reentered {
				t.Fatal("expected real Hide() callback reversal to run")
			}
			if !w.Visible() || !child.Visible() || w.ime.nativeHidden || child.ime.nativeHidden {
				t.Fatalf("reversed hide->activate must restore W and C natively: W(vis=%v,nh=%v) C(vis=%v,nh=%v)",
					w.Visible(), w.ime.nativeHidden, child.Visible(), child.ime.nativeHidden)
			}
			if fws["W"].showNoActCnt != 1 || fws["W"].activateCnt != 0 {
				t.Fatalf("blocked reversed W under pendingHide must use ShowWithoutActivating x1 and Activate x0: showNoAct=%d act=%d",
					fws["W"].showNoActCnt, fws["W"].activateCnt)
			}
			if fws["C"].showNoActCnt != 1 {
				t.Fatalf("restored child C must use ShowWithoutActivating x1, got %d", fws["C"].showNoActCnt)
			}
			if fws["Q"].activateCnt < 1 {
				t.Fatalf("external AppModal Q must be focused, activateCnt=%d", fws["Q"].activateCnt)
			}
			openedQ.Close()

			// Case 3: outer_show_restores_hidden_children_without_activate_intent.
			w.Hide()
			fws["C"].showNoActCnt = 0
			fws["W"].activateCnt = 0
			fws["W"].showNoActCnt = 0
			w.ime.convergeDepth++
			w.show()
			w.ime.pendingActivate = false
			w.ime.convergeDepth--
			w.flushNativeLifecycle()
			if !child.Visible() || fws["C"].showNoActCnt != 1 || fws["W"].showNoActCnt != 1 || fws["W"].activateCnt != 0 {
				t.Fatalf("non-activating show subtree restore mismatch: C.vis=%v C.showNoAct=%d W.showNoAct=%d W.act=%d",
					child.Visible(), fws["C"].showNoActCnt, fws["W"].showNoActCnt, fws["W"].activateCnt)
			}

			// Case 4: already-visible window nested Activate records pendingActivate and flushes Activate().
			fws["W"].activateCnt = 0
			w.ime.convergeDepth++
			w.Activate()
			if !w.ime.pendingActivate {
				t.Fatal("expected pendingActivate=true for visible nested Activate")
			}
			w.ime.convergeDepth--
			w.flushNativeLifecycle()
			if fws["W"].activateCnt != 1 || w.ime.pendingActivate {
				t.Fatalf("nested Activate flush activateCnt=%d pendingActivate=%v, want 1/false",
					fws["W"].activateCnt, w.ime.pendingActivate)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_hide_reversed_by_activate", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer p.Close()
		c := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: p.win, Root: Div()})
		defer c.Close()

		p.win.ime.convergeDepth++
		p.win.hide()
		p.win.hideSubtreeByParent()
		p.win.Activate()
		p.win.ime.convergeDepth--
		p.win.flushNativeLifecycle()
		if !p.win.Visible() || !c.win.Visible() || !p.win.Active() {
			t.Fatalf("headless hide reversed by activate mismatch: P(vis=%v,act=%v) C(vis=%v)",
				p.win.Visible(), p.win.Active(), c.win.Visible())
		}
	})
}

func TestParentCloseCascadeAndOnCloseRequest(t *testing.T) {
	t.Run("post_order_query_veto_modal_confirm_and_recursion_guards", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var order []string
		winA := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer winA.Close()
		winB := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winA.win, Root: Div()})
		defer winB.Close()
		winC := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: winB.win, Root: Div()})
		defer winC.Close()

		winC.win.meta.onCloseRequest = func(*Cx) bool {
			order = append(order, "C")
			return true
		}
		vetoB := true
		winB.win.meta.onCloseRequest = func(*Cx) bool {
			order = append(order, "B")
			// Recursive RequestClose on t inside its own OnCloseRequest must be rejected idempotently.
			winB.RequestClose()
			return !vetoB
		}
		winA.win.meta.onCloseRequest = func(*Cx) bool {
			order = append(order, "A")
			return true
		}

		winB.SetWindowActive(false)
		winA.RequestClose()
		if !slices.Equal(order, []string{"C", "B"}) || winA.win.Closed() || winB.win.Closed() || winC.win.Closed() {
			t.Fatalf("veto at B mismatch: order=%v closed=(%v,%v,%v)", order, winA.win.Closed(), winB.win.Closed(), winC.win.Closed())
		}
		if !winB.win.Active() {
			t.Fatal("vetoing window B must be activated")
		}

		// Opening a modal confirmation dialog inside OnCloseRequest succeeds and focuses it with zero spurious beep.
		var confirmHC *headlessCore
		vetoB = false
		winA.win.meta.onCloseRequest = func(*Cx) bool {
			order = append(order, "A-confirm")
			confirmHC = newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Parent: winA.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
			})
			return false
		}
		order = nil
		winA.RequestClose()
		if confirmHC == nil || !winA.Blocked() || !confirmHC.win.Active() || winA.win.Closed() {
			t.Fatalf("OnCloseRequest opening modal confirm failed: confirm=%v A.blk=%v confirm.act=%v",
				confirmHC != nil, winA.Blocked(), confirmHC != nil && confirmHC.win.Active())
		}
		confirmHC.Close()

		// Headless committing close reentrancy guard: child unmount reentering parent RequestClose/Close is idempotent.
		reenteredClose := false
		winChildUnmount := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Parent: winA.win,
			Root: Mount(func(*InitContext) *mountHookComp {
				return &mountHookComp{onUnmount: func() {
					reenteredClose = true
					winA.RequestClose()
					winA.Close()
				}}
			}),
		})
		_ = winChildUnmount
		winA.win.meta.onCloseRequest = func(*Cx) bool { return true }
		winA.RequestClose()
		if !reenteredClose || !winA.win.Closed() || !winB.win.Closed() || !winC.win.Closed() {
			t.Fatalf("reentrant close cascade failed: reentered=%v closed=(%v,%v,%v)",
				reenteredClose, winA.win.Closed(), winB.win.Closed(), winC.win.Closed())
		}
	})

	t.Run("real_window_close_request_aborts_if_child_on_closed_opens_modal_on_sibling", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var log []string
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
				log:            &log,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			winA, err := a.OpenWindow(WindowOptions{Title: "A"}, Div())
			if err != nil {
				t.Fatalf("open A: %v", err)
			}
			var winS *Window
			_, err = a.OpenWindow(WindowOptions{
				Title:  "C",
				Parent: winA,
				OnClosed: func() {
					_, err := a.OpenWindow(WindowOptions{
						Title:  "M",
						Parent: winS,
						Kind:   WindowKindDialog,
						Modal:  WindowModalityWindow,
					}, Div())
					if err != nil {
						t.Errorf("open M under S: %v", err)
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			winS, err = a.OpenWindow(WindowOptions{Title: "S", Parent: winA}, Div())
			if err != nil {
				t.Fatalf("open S: %v", err)
			}

			// User requests close on A: C closes first, opens modal M under S,
			// which blocks A so handleCloseRequested MUST abort and return false without closing S or A.
			if allowed := fws["A"].h.CloseRequested(); allowed {
				t.Fatal("handleCloseRequested must abort and return false when C.OnClosed opens modal blocking A")
			}
			if winA.Closed() || winS.Closed() || !winA.isModalBlocked() {
				t.Fatalf("expected A and S to remain open with A blocked: A.closed=%v S.closed=%v A.blk=%v",
					winA.Closed(), winS.Closed(), winA.isModalBlocked())
			}

			// Closing M via user CloseRequested must unblock S & A BEFORE returning true to platform.
			log = nil
			if allowed := fws["M"].h.CloseRequested(); !allowed {
				t.Fatal("unblocked modal M CloseRequested should return true")
			}
			if !slices.Contains(log, "S:scope=none") || !slices.Contains(log, "A:scope=none") {
				t.Fatalf("modal M CloseRequested must unblock ancestors before returning true, log=%v", log)
			}
			fws["M"].Close()
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestParentHideShowCascadeAndUtilityQuit(t *testing.T) {
	t.Run("hide_unblocks_before_native_hide_and_child_file_panel_unblocks_first", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var log []string
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
				log:            &log,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			log = nil
			m.Hide()
			idxUnblock := slices.Index(log, "P:scope=none")
			idxHide := slices.Index(log, "M:hide")
			if idxUnblock < 0 || idxHide < 0 || idxUnblock > idxHide {
				t.Fatalf("Window.Hide must unblock parent before native Hide, log=%v", log)
			}

			// Non-modal child holding a file panel: hiding P must unblock P before child native Hide.
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			a.ensureFileDialogStub().hold = true
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: c}, func([]FileHandle, error) {})
			if !p.isModalBlocked() {
				t.Fatal("P must be blocked by child C's file panel")
			}
			// Mark P unblocked when C hides during P.Hide() cascade.
			log = nil
			p.Hide()
			idxPUnblock := slices.Index(log, "P:scope=none")
			idxCHide := slices.Index(log, "C:hide")
			if idxPUnblock < 0 || idxCHide < 0 || idxPUnblock > idxCHide {
				t.Fatalf("hiding child with file panel must unblock parent before child native Hide, log=%v", log)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("hide_cascade_panic_clears_unhidden_child_flags", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer p.Close()
		c1 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: p.win, Root: Div()})
		defer c1.Close()
		c2 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: p.win, Root: Div()})
		defer c2.Close()

		// Trigger a panic while hiding c1 (post-order hides c1 before c2) via OnGeometryChange on fullscreen normalization.
		c1.win.setHeadlessWindowState(WindowStateFullScreen)
		c1.win.meta.onGeometryChange = nil
		// Inject panic via c1's active overlay OnDismiss during c1.hide().
		c1Dismiss := NewState(true)
		c1Anchor := NewRef()
		c1Panic := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Parent: p.win,
			Root: Func(func(cx *Cx) Element {
				if !c1Dismiss.Get(cx) {
					return Div().Ref(c1Anchor)
				}
				return Column(
					Div().Ref(c1Anchor).Style(NewStyle().Width(20).Height(20).Build()),
					Overlay(OverlaySpec{
						AnchorRef:             c1Anchor,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							panic("child_hide_boom")
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						},
					}),
				)
			}),
		})
		defer c1Panic.Close()
		c3 := newHeadlessCore(corebridge.HeadlessConfig{App: app, Parent: p.win, Root: Div()})
		defer c3.Close()

		var pv any
		func() {
			defer func() { pv = recover() }()
			p.win.Hide()
		}()
		if pv != "child_hide_boom" {
			t.Fatalf("expected child_hide_boom panic, got %v", pv)
		}
		// Zero-callback unwind contract: child panic stops sibling traversal immediately,
		// clears unhidden sibling c3's hiddenByParent, and schedules App safepoint.
		if !c3.win.Visible() || c3.win.meta.modalFlags&winModalHiddenByParent != 0 || !app.modal.safepointSched() {
			t.Fatalf("after child panic unwind, c3 must remain visible without hiddenByParent until safepoint: vis=%v flags=%v sched=%v",
				c3.win.Visible(), c3.win.meta.modalFlags, app.modal.safepointSched())
		}
		// Safepoint symmetrically hides remaining visible sibling c3 under hidden parent p.
		c3.Frame()
		if c3.win.Visible() || c3.win.meta.modalFlags&winModalHiddenByParent == 0 {
			t.Fatalf("safepoint did not symmetrically hide sibling c3 with hiddenByParent: vis=%v flags=%v",
				c3.win.Visible(), c3.win.meta.modalFlags)
		}
		p.win.Activate()
		if !c3.win.Visible() || c3.win.meta.modalFlags&winModalHiddenByParent != 0 {
			t.Fatalf("re-activating p did not restore c3 and clear hiddenByParent: vis=%v flags=%v",
				c3.win.Visible(), c3.win.meta.modalFlags)
		}

		// When a child callback reverses p back to visible before panicking, unwind runs
		// zero secondary callbacks (c3Unhidden stays visible without hiddenByParent, c2Panic
		// stays hidden until safepoint) and schedules App safepoint to restore c2Panic.
		app2 := NewApp()
		defer app2.closeApp()
		p2 := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div()})
		defer p2.Close()
		c2Anchor := NewRef()
		c2Panic := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app2,
			Parent: p2.win,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div().Ref(c2Anchor).Style(NewStyle().Width(20).Height(20).Build()),
					Overlay(OverlaySpec{
						AnchorRef:             c2Anchor,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							p2.win.Activate()
							panic("child_hide_reverse_boom")
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						},
					}),
				)
			}),
		})
		defer c2Panic.Close()
		c3Unhidden := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Parent: p2.win, Root: Div()})
		defer c3Unhidden.Close()
		var pv2 any
		func() {
			defer func() { pv2 = recover() }()
			p2.win.Hide()
		}()
		if pv2 != "child_hide_reverse_boom" {
			t.Fatalf("expected child_hide_reverse_boom panic, got %v", pv2)
		}
		if !p2.win.Visible() || c2Panic.win.Visible() || !app2.modal.safepointSched() {
			t.Fatalf("unwind must keep reversed p2 visible, defer c2Panic restore to safepoint: p2Vis=%v c2Vis=%v sched=%v",
				p2.win.Visible(), c2Panic.win.Visible(), app2.modal.safepointSched())
		}
		if !c3Unhidden.win.Visible() || c3Unhidden.win.meta.modalFlags&winModalHiddenByParent != 0 {
			t.Fatalf("unhidden sibling c3Unhidden kept stale hiddenByParent after reversal panic: vis=%v flags=%v",
				c3Unhidden.win.Visible(), c3Unhidden.win.meta.modalFlags)
		}
		p2.Frame()
		if !p2.win.Visible() || app2.modal.syncDirty() || app2.modal.reconcileDirty() {
			t.Fatalf("safepoint did not settle reversed parent p2: vis=%v syncDirty=%v recDirty=%v",
				p2.win.Visible(), app2.modal.syncDirty(), app2.modal.reconcileDirty())
		}
		if !c2Panic.win.Visible() || c2Panic.win.meta.modalFlags&winModalHiddenByParent != 0 {
			t.Fatalf("safepoint did not restore already-hidden child c2Panic and clear hiddenByParent: vis=%v flags=%v",
				c2Panic.win.Visible(), c2Panic.win.meta.modalFlags)
		}
	})

	t.Run("non_activating_and_legacy_fallback_subtree_restore", func(t *testing.T) {
		for _, legacy := range []bool{false, true} {
			name := "non_activating_backend"
			if legacy {
				name = "legacy_modal_only_backend"
			}
			t.Run(name, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				var log []string
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					base := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
					if legacy {
						return &fakeModalLegacyWindow{fakeRealWindow: base, name: opts.Title, log: &log}, nil
					}
					return &fakeModalScopeWindow{fakeRealWindow: base, name: opts.Title, log: &log}, nil
				}

				app := NewApp()
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
					if err != nil {
						t.Fatalf("open P: %v", err)
					}
					_, err = a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
					if err != nil {
						t.Fatalf("open C: %v", err)
					}
					p.Hide()
					log = nil
					p.Activate()
					if legacy {
						if !slices.Equal(log, []string{"C:activate", "P:activate"}) {
							t.Fatalf("legacy restore log = %v, want [C:activate P:activate]", log)
						}
					} else {
						if !slices.Equal(log, []string{"C:show_no_activate", "P:activate"}) {
							t.Fatalf("non-activating restore log = %v, want [C:show_no_activate P:activate]", log)
						}
					}
					a.Quit()
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform: %v", err)
				}
			})
		}
	})

	t.Run("utility_quit_on_last_real_and_headless", func(t *testing.T) {
		// Real window with quitOnLast=true: closing last primary closes Utility and calls plat.Quit() & GPU.close exactly once.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			mainWin, err := a.OpenWindow(WindowOptions{Title: "Main"}, Div())
			if err != nil {
				t.Fatalf("open Main: %v", err)
			}
			utilWin, err := a.OpenWindow(WindowOptions{Title: "Util", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open Util: %v", err)
			}
			mainWin.Close()
			if !utilWin.Closed() {
				t.Fatal("closing last primary with quitOnLast=true must close remaining Utility window")
			}
			if got := plat.quitCalls.Load(); got != 1 {
				t.Fatalf("plat.Quit calls = %d, want 1", got)
			}
			if gpuBE.closeCnt != 1 {
				t.Fatalf("gpu.close calls = %d, want 1", gpuBE.closeCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// Real window with quitOnLast=false: closing last primary keeps Utility alive and does NOT quit.
		plat2 := newFakeRealPlatform()
		gpuBE2 := &fakeGPUBackend{}
		app2 := NewApp()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE2, nil }, func(a *App) error {
			a.SetQuitOnLastWindowClosed(false)
			mainWin, err := a.OpenWindow(WindowOptions{Title: "Main"}, Div())
			if err != nil {
				t.Fatalf("open Main: %v", err)
			}
			utilWin, err := a.OpenWindow(WindowOptions{Title: "Util", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open Util: %v", err)
			}
			mainWin.Close()
			if utilWin.Closed() || plat2.quitCalls.Load() != 0 {
				t.Fatalf("quitOnLast=false must keep Utility alive: closed=%v quit=%d", utilWin.Closed(), plat2.quitCalls.Load())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform 2: %v", err)
		}

		// Headless: quitOnLast=true vs quitOnLast=false.
		hApp := NewApp()
		defer hApp.closeApp()
		hMain := newHeadlessCore(corebridge.HeadlessConfig{App: hApp, Root: Div()})
		hUtil := newHeadlessCore(corebridge.HeadlessConfig{App: hApp, Kind: uint8(WindowKindUtility), Root: Div()})
		hMain.Close()
		if !hUtil.win.Closed() {
			t.Fatal("headless quitOnLast=true must close remaining Utility when last primary closes")
		}

		hApp2 := NewApp()
		defer hApp2.closeApp()
		hApp2.SetQuitOnLastWindowClosed(false)
		hMain2 := newHeadlessCore(corebridge.HeadlessConfig{App: hApp2, Root: Div()})
		hUtil2 := newHeadlessCore(corebridge.HeadlessConfig{App: hApp2, Kind: uint8(WindowKindUtility), Root: Div()})
		defer hUtil2.Close()
		hMain2.Close()
		if hUtil2.win.Closed() {
			t.Fatal("headless quitOnLast=false must keep Utility open")
		}
	})
}

func TestRealHostSetModalBlockedOrderAndFilePanelUnion(t *testing.T) {
	t.Run("unblock_before_block_four_state_transitions_and_last_modal_no_shortcut", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var log []string
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
				log:            &log,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			s1, err := a.OpenWindow(WindowOptions{
				Title: "S1", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open S1: %v", err)
			}
			if p.platModalBlockScope() != platform.ModalBlockDirectSheetHost {
				t.Fatalf("P scope = %v, want DirectSheetHost", p.platModalBlockScope())
			}

			// Add Utility window modal under S1 -> P transitions DirectSheetHost -> DescendantNonSheet.
			u, err := a.OpenWindow(WindowOptions{
				Title: "U", Parent: s1, Kind: WindowKindUtility, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open U: %v", err)
			}
			if p.platModalBlockScope() != platform.ModalBlockDescendantNonSheet || s1.platModalBlockScope() != platform.ModalBlockDescendantNonSheet {
				t.Fatalf("scopes after U = (P:%v, S1:%v), want DescendantNonSheet", p.platModalBlockScope(), s1.platModalBlockScope())
			}

			// Open AppModal Q -> P and S1 transition to AppExternal.
			q, err := a.OpenWindow(WindowOptions{
				Title: "Q", Kind: WindowKindDialog, Modal: WindowModalityApplication,
			}, Div())
			if err != nil {
				t.Fatalf("open Q: %v", err)
			}
			if p.platModalBlockScope() != platform.ModalBlockAppExternal || s1.platModalBlockScope() != platform.ModalBlockAppExternal {
				t.Fatalf("scopes under Q = (P:%v, S1:%v), want AppExternal", p.platModalBlockScope(), s1.platModalBlockScope())
			}

			// Close Q -> AppExternal -> DescendantNonSheet; close U -> DescendantNonSheet -> DirectSheetHost.
			q.Close()
			if p.platModalBlockScope() != platform.ModalBlockDescendantNonSheet || s1.platModalBlockScope() != platform.ModalBlockDescendantNonSheet {
				t.Fatalf("scopes after closing Q = (P:%v, S1:%v), want DescendantNonSheet", p.platModalBlockScope(), s1.platModalBlockScope())
			}
			u.Close()
			if p.platModalBlockScope() != platform.ModalBlockDirectSheetHost || s1.platModalBlockScope() != platform.ModalBlockNone {
				t.Fatalf("scopes after closing U = (P:%v, S1:%v), want DirectSheetHost/None", p.platModalBlockScope(), s1.platModalBlockScope())
			}

			// Closing the LAST modal S1 must NOT shortcut and MUST deliver scope=none BEFORE native close.
			log = nil
			s1.Close()
			idxUnblock := slices.Index(log, "P:scope=none")
			idxClose := slices.Index(log, "S1:close")
			if idxUnblock < 0 || idxClose < 0 || idxUnblock > idxClose {
				t.Fatalf("last modal close must unblock P before native close, log=%v", log)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_file_panel_plus_app_modal_deactivates_and_rejects_closing_parent", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		win := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div()})
		defer win.Close()
		win.HoldFileDialogs(true)

		// Own file panel blocks win while keeping headless active=true.
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: win.win}, func([]FileHandle, error) {})
		if !win.Blocked() || !win.win.Active() {
			t.Fatalf("own file panel state mismatch: blocked=%v active=%v", win.Blocked(), win.win.Active())
		}

		// Adding an AppModal on top of existing file panel block MUST deactivate headless win.
		q := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer q.Close()
		if win.win.Active() {
			t.Fatal("overlaying AppModal onto file-panel-blocked headless window must set active=false")
		}
		q.Close()
		win.PendingFileDialogs()[0].CompleteNativeClose()

		// startFileDialog rejects parent with winModalClosingTree set.
		var gotErr error
		win.win.meta.modalFlags |= winModalClosingTree
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: win.win}, func(_ []FileHandle, err error) {
			gotErr = err
		})
		win.win.meta.modalFlags &^= winModalClosingTree
		win.Settle()
		if !errors.Is(gotErr, ErrInvalidInput) {
			t.Fatalf("startFileDialog on closing parent err = %v, want ErrInvalidInput", gotErr)
		}

		// startFileDialog rejects parent that is already modal-blocked by a WindowModal child or AppModal.
		childModal := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Parent: win.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		var blockedOpenErr, blockedSaveErr error
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: win.win}, func(_ []FileHandle, err error) {
			blockedOpenErr = err
		})
		app.SaveFile(context.Background(), SaveFileOptions{Parent: win.win}, func(_ FileHandle, err error) {
			blockedSaveErr = err
		})
		win.Settle()
		if !errors.Is(blockedOpenErr, ErrUnavailable) || !errors.Is(blockedSaveErr, ErrUnavailable) {
			t.Fatalf("file dialog on modal-blocked parent errs = (%v, %v), want ErrUnavailable",
				blockedOpenErr, blockedSaveErr)
		}
		childModal.Close()

		appModal := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		var appModalOpenErr error
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: win.win}, func(_ []FileHandle, err error) {
			appModalOpenErr = err
		})
		win.Settle()
		if !errors.Is(appModalOpenErr, ErrUnavailable) {
			t.Fatalf("file dialog on app-modal-blocked parent err = %v, want ErrUnavailable", appModalOpenErr)
		}
		appModal.Close()
	})

	t.Run("dual_sided_panic_rollback_dirty_unblock_and_safepoint_continuation", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}

			// (a) Platform mutates local scope then panics before effectsApplied=true:
			// both platform and core roll back local scope, app stays dirty, retry replays cleanly.
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Hidden: true, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open hidden M: %v", err)
			}
			panicOnce := true
			fws["P"].effectsApplied = false
			fws["P"].onSetScope = func(w *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if panicOnce && scope == platform.ModalBlockDirectSheetHost {
					panicOnce = false
					panic("plat_set_scope_boom")
				}
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				m.Activate()
			}()
			if pv != "plat_set_scope_boom" {
				t.Fatalf("expected plat_set_scope_boom, got %v", pv)
			}
			if !a.modal.syncDirty() || fws["P"].localScope != platform.ModalBlockNone || fws["P"].effectsApplied || p.platModalBlockScope() != platform.ModalBlockNone || p.meta.modalFlags&winModalBlocked != 0 {
				t.Fatalf("panic rollback mismatch: dirty=%v platScope=%v applied=%v coreScope=%v blockedFlag=%v",
					a.modal.syncDirty(), fws["P"].localScope, fws["P"].effectsApplied, p.platModalBlockScope(), p.meta.modalFlags&winModalBlocked != 0)
			}
			// Retry syncModalState replays SetModalBlockScope and sets effectsApplied + winModalBlocked.
			a.syncModalState()
			if a.modal.syncDirty() || !fws["P"].effectsApplied || p.platModalBlockScope() != platform.ModalBlockDirectSheetHost || p.meta.modalFlags&winModalBlocked == 0 {
				t.Fatalf("retry after platform panic failed: dirty=%v applied=%v scope=%v blockedFlag=%v",
					a.modal.syncDirty(), fws["P"].effectsApplied, p.platModalBlockScope(), p.meta.modalFlags&winModalBlocked != 0)
			}

			// Phase 1 dirty unblock: dirtying sync inside SetModalBlockScope(None) still runs local unblock next pass.
			dirtyOnce := true
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if dirtyOnce && scope == platform.ModalBlockNone {
					dirtyOnce = false
					a.syncModalState() // reentrant call sets a.modal.syncDirty()
				}
			}
			m.Close()
			if p.meta.modalFlags&winModalBlocked != 0 || p.platModalBlockScope() != platform.ModalBlockNone {
				t.Fatalf("Phase 1 dirty retry missed local unblock: flags=%v scope=%v", p.meta.modalFlags, p.platModalBlockScope())
			}

			// (b) Exhausting 16 sync steps schedules UI safepoint continuation via App.Post.
			fws["P"].onSetScope = nil
			dirtyCount := 0
			m3, err := a.OpenWindow(WindowOptions{
				Title: "M3", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M3: %v", err)
			}
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, _ platform.ModalBlockScope) {
				if dirtyCount < 20 {
					dirtyCount++
					// Flip m3 participation on every platform callback so all 16 passes remain dirty.
					m3.meta.modalFlags ^= winModalUnblockingForClose
					a.modal.setSyncDirty()
				}
			}
			m3.meta.modalFlags |= winModalUnblockingForClose
			a.syncModalState()
			if !a.modal.safepointSched() {
				t.Fatal("expected syncModalState to schedule safepoint continuation when dirty persists")
			}
			fws["P"].onSetScope = nil
			m3.meta.modalFlags &^= winModalUnblockingForClose
			plat.drainPosts()
			if a.modal.safepointSched() || a.modal.syncDirty() {
				t.Fatalf("safepoint continuation did not settle: scheduled=%v dirty=%v", a.modal.safepointSched(), a.modal.syncDirty())
			}
			m3.Close()
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// (c) User post-event panic inside interruptForModalBlock rolls back winModalBlocked and replays.
		hApp := NewApp()
		defer hApp.closeApp()
		panicDismiss := false
		dismissCalls := 0
		openState := NewState(false)
		hAnchor := NewRef()
		hP := newHeadlessCore(corebridge.HeadlessConfig{
			App: hApp,
			Root: Func(func(cx *Cx) Element {
				if !openState.Get(cx) {
					return Div().Ref(hAnchor)
				}
				return Column(
					Div().Ref(hAnchor).Style(NewStyle().Width(20).Height(20).Build()),
					Overlay(OverlaySpec{
						AnchorRef:             hAnchor,
						Placement:             OverlayBelow,
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							dismissCalls++
							if panicDismiss {
								panicDismiss = false
								panic("interrupt_dismiss_boom")
							}
							openState.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build())
						},
					}),
				)
			}),
		})
		defer hP.Close()
		hM := newHeadlessCore(corebridge.HeadlessConfig{
			App: hApp, Parent: hP.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		// Hide M before arming the overlay so activating M triggers syncModalState without destroying M on unwind.
		hM.win.Hide()
		hP.Frame()
		openState.Set(true)
		hP.Settle()
		dismissCalls = 0
		panicDismiss = true
		var hpv any
		func() {
			defer func() { hpv = recover() }()
			hM.win.Activate()
		}()
		if hpv != "interrupt_dismiss_boom" {
			t.Fatalf("expected interrupt_dismiss_boom, got %v", hpv)
		}
		if !hApp.modal.syncDirty() || hP.win.meta.modalFlags&winModalBlocked != 0 {
			t.Fatalf("interrupt panic rollback mismatch: dirty=%v blockedFlag=%v",
				hApp.modal.syncDirty(), hP.win.meta.modalFlags&winModalBlocked != 0)
		}
		// Second syncModalState replays interruptForModalBlock cleanly.
		hApp.syncModalState()
		if hApp.modal.syncDirty() || dismissCalls != 2 || hP.win.meta.modalFlags&winModalBlocked == 0 || hP.win.Active() {
			t.Fatalf("retry after interrupt panic failed: dirty=%v dismissCalls=%d blockedFlag=%v active=%v",
				hApp.modal.syncDirty(), dismissCalls, hP.win.meta.modalFlags&winModalBlocked != 0, hP.win.Active())
		}
		hM.Close()
	})
}

func TestAgentModalWindowInfoAndBlocking(t *testing.T) {
	app := newInitializedApp()
	defer app.closeApp()
	app.SetAgentCapability(Sensitive)
	appMutateAct := NewAction("app.mutate", Mutate)
	appSensitiveAct := NewAction("app.sensitive", Sensitive)
	winMutateAct := NewAction("win.mutate", Mutate)
	app.On(appMutateAct.Handle(func(*Cx) error { return nil }))
	app.On(appSensitiveAct.Handle(func(*Cx) error { return nil }))
	app.On(winMutateAct.Handle(func(*Cx) error { return nil }))

	secState := NewTextFieldState("secret")
	disSecState := NewTextFieldState("disabled-secret")
	root := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Title:  "Root",
		Width:  240,
		Height: 160,
		Root: Column(
			Div().ID("btn").Style(NewStyle().Width(80).Height(30).Build()).OnClick(func(*Cx) {}),
			EditableText(EditableTextSpec{State: secState, Secure: true}).ID("sec").Style(NewStyle().Width(80).Height(30).Build()),
			EditableText(EditableTextSpec{State: disSecState, Secure: true}).ID("dis_sec").Disabled(true).Style(NewStyle().Width(80).Height(30).Build()),
		),
	})
	defer root.Close()
	util := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "Util", Parent: root.win, Kind: uint8(WindowKindUtility), Root: Div(),
	})
	defer util.Close()
	dlg := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "Dlg", Parent: root.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer dlg.Close()

	rt := &appBridgeHandle{app: app}
	wins := rt.AgentWindows()
	byTitle := make(map[string]corebridge.AgentWindowInfo, len(wins))
	for _, info := range wins {
		byTitle[info.Title] = info
	}
	if got := byTitle["Root"]; got.Kind != "" || got.Modal != "" || got.Parent != "" {
		t.Fatalf("Root AgentWindowInfo = %+v, want empty Kind/Modal/Parent", got)
	}
	if got := byTitle["Util"]; got.Kind != "utility" || got.Modal != "" || got.Parent != windowAgentID(root.win.id) {
		t.Fatalf("Util AgentWindowInfo = %+v, want kind=utility modal=\"\" parent=%s", got, windowAgentID(root.win.id))
	}
	if got := byTitle["Dlg"]; got.Kind != "dialog" || got.Modal != "window" || got.Parent != windowAgentID(root.win.id) {
		t.Fatalf("Dlg AgentWindowInfo = %+v, want kind=dialog modal=window parent=%s", got, windowAgentID(root.win.id))
	}
	if blockerID, blocked := rt.AgentAppModalBlocker(); blocked || blockerID != "" {
		t.Fatalf("AgentAppModalBlocker without AppModal = (%q, %v), want (\"\", false)", blockerID, blocked)
	}

	// Read-only Observe and Screenshot remain available on modal-blocked root.
	rootAW := root.win.agentWindow()
	obs, obsErr := rootAW.Observe(true, corebridge.AgentCapRead)
	if obsErr != nil || obs.Rev == 0 {
		t.Fatalf("Observe on modal-blocked root failed: err=%v rev=%d", obsErr, obs.Rev)
	}
	var ssCalled bool
	var ssErr *corebridge.AgentError
	rootAW.Screenshot(true, func(_ *image.RGBA, aerr *corebridge.AgentError) {
		ssCalled = true
		ssErr = aerr
	})
	if !ssCalled || (ssErr != nil && ssErr.Code == corebridge.AgentErrDisabled) {
		t.Fatalf("Screenshot on modal-blocked root rejected as disabled: called=%v err=%+v", ssCalled, ssErr)
	}

	// ErrDenied takes strict precedence over modal ErrDisabled for OnClick (Mutate) and Secure (Sensitive).
	resBtnDenied := root.win.actForAgent(corebridge.AgentActRequest{
		Rev: obs.Rev, Target: "btn", Op: "activate",
		GrantedCap: corebridge.AgentCapInteract, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resBtnDenied.Err == nil || resBtnDenied.Err.Code != corebridge.AgentErrDenied || !strings.Contains(resBtnDenied.Err.Message, "mutate") {
		t.Fatalf("OnClick act with CapInteract = %+v, want AgentErrDenied(mutate)", resBtnDenied.Err)
	}
	resSecDenied := root.win.actForAgent(corebridge.AgentActRequest{
		Rev: obs.Rev, Target: "sec", Op: "set_value", Value: []byte(`"x"`),
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resSecDenied.Err == nil || resSecDenied.Err.Code != corebridge.AgentErrDenied || !strings.Contains(resSecDenied.Err.Message, "sensitive") {
		t.Fatalf("Secure set_value with CapMutate = %+v, want AgentErrDenied(sensitive)", resSecDenied.Err)
	}
	// Disabled Secure field must NOT leak Sensitive requirement (returns modal ErrDisabled at CapMutate).
	resDisSec := root.win.actForAgent(corebridge.AgentActRequest{
		Rev: obs.Rev, Target: "dis_sec", Op: "set_value", Value: []byte(`"x"`),
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resDisSec.Err == nil || resDisSec.Err.Code != corebridge.AgentErrDisabled || strings.Contains(resDisSec.Err.Message, "sensitive") {
		t.Fatalf("disabled Secure set_value with CapMutate = %+v, want AgentErrDisabled without sensitive leak", resDisSec.Err)
	}
	// With sufficient capability, Act and Invoke return AgentErrDisabled naming dlg's agent ID.
	wantBlockerMsg := "window is blocked by modal window " + windowAgentID(dlg.win.id)
	resActBlocked := root.win.actForAgent(corebridge.AgentActRequest{
		Rev: obs.Rev, Target: "btn", Op: "activate",
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resActBlocked.Err == nil || resActBlocked.Err.Code != corebridge.AgentErrDisabled || resActBlocked.Err.Message != wantBlockerMsg {
		t.Fatalf("Act on modal-blocked root = %+v, want ErrDisabled(%q)", resActBlocked.Err, wantBlockerMsg)
	}
	resInvDenied := root.win.invokeForAgent(corebridge.AgentInvokeRequest{
		Action: "win.mutate", GrantedCap: corebridge.AgentCapInteract, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resInvDenied.Err == nil || resInvDenied.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("Invoke with insufficient cap = %+v, want AgentErrDenied", resInvDenied.Err)
	}
	resInvBlocked := root.win.invokeForAgent(corebridge.AgentInvokeRequest{
		Action: "win.mutate", GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resInvBlocked.Err == nil || resInvBlocked.Err.Code != corebridge.AgentErrDisabled || resInvBlocked.Err.Message != wantBlockerMsg {
		t.Fatalf("Invoke on modal-blocked root = %+v, want ErrDisabled(%q)", resInvBlocked.Err, wantBlockerMsg)
	}

	// Pure file-panel-only blocking returns fixed message "window is blocked by modal file panel".
	dlg.Close()
	root.HoldFileDialogs(true)
	app.OpenFiles(context.Background(), OpenFileOptions{Parent: root.win}, func([]FileHandle, error) {})
	resFPBlocked := root.win.actForAgent(corebridge.AgentActRequest{
		Rev: obs.Rev, Target: "btn", Op: "activate",
		GrantedCap: corebridge.AgentCapMutate, HiddenMaxCap: corebridge.AgentCapSensitive,
	})
	if resFPBlocked.Err == nil || resFPBlocked.Err.Code != corebridge.AgentErrDisabled || resFPBlocked.Err.Message != "window is blocked by modal file panel" {
		t.Fatalf("Act on file-panel-blocked root = %+v, want fixed file panel message", resFPBlocked.Err)
	}
	root.PendingFileDialogs()[0].CompleteNativeClose()
	root.Settle()

	// Unowned file panel blocks AgentInvokeApp after ErrDenied.
	app.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {})
	app.SetAgentCapability(Mutate)
	if res := rt.AgentInvokeApp("app.sensitive", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrDenied {
		t.Fatalf("AgentInvokeApp ErrDenied-first = %+v, want AgentErrDenied", res.Err)
	}
	if res := rt.AgentInvokeApp("app.mutate", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Err.Message != "application is blocked by modal file panel" {
		t.Fatalf("AgentInvokeApp under unowned file panel = %+v, want file panel disabled", res.Err)
	}
	root.PendingFileDialogs()[0].CompleteNativeClose()
	root.Settle()

	// Application-modal window (with nested leaf window modal) reports leaf ID in AgentAppModalBlocker and blocks AgentInvokeApp.
	appModal := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "AppModal", Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
	})
	defer appModal.Close()
	leafModal := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "LeafModal", Parent: appModal.win, Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer leafModal.Close()
	if info := appModal.win.agentWindowInfo(); info.Modal != "application" {
		t.Fatalf("AppModal info.Modal = %q, want application", info.Modal)
	}
	wantLeafID := windowAgentID(leafModal.win.id)
	if gotID, blocked := rt.AgentAppModalBlocker(); !blocked || gotID != wantLeafID {
		t.Fatalf("AgentAppModalBlocker = (%q, %v), want (%q, true)", gotID, blocked, wantLeafID)
	}
	if res := rt.AgentInvokeApp("app.mutate", nil, json.Unmarshal); res.Err == nil || res.Err.Code != corebridge.AgentErrDisabled || res.Err.Message != "application is blocked by modal window "+wantLeafID {
		t.Fatalf("AgentInvokeApp under AppModal = %+v, want disabled naming %s", res.Err, wantLeafID)
	}
}

func TestSubtreeHideReversalRestoresDeepDescendants(t *testing.T) {
	t.Run("real_three_level_tree_reverses_inside_grandchild_hide", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			var onGrandchildDismiss func()
			gOvOpen := NewState(true)
			g, err := a.OpenWindow(WindowOptions{Title: "G", Parent: c}, Func(func(cx *Cx) Element {
				var ov Element
				if gOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gOvOpen.Set(false)
							if onGrandchildDismiss != nil {
								onGrandchildDismiss()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open G: %v", err)
			}
			// Explicitly hidden branch whose own child was hidden by parent must stay hidden (truncated).
			hExp, err := a.OpenWindow(WindowOptions{Title: "HExp", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open HExp: %v", err)
			}
			gh, err := a.OpenWindow(WindowOptions{Title: "GH", Parent: hExp}, Div())
			if err != nil {
				t.Fatalf("open GH: %v", err)
			}
			hExp.Hide()
			if hExp.Visible() || gh.Visible() || gh.meta.modalFlags&winModalHiddenByParent == 0 {
				t.Fatalf("expected HExp and GH hidden with GH hiddenByParent: HExp=%v GH=%v flags=%v",
					hExp.Visible(), gh.Visible(), gh.meta.modalFlags)
			}

			// Render G's overlay and make G active so post-order hide of G fires OnDismiss before C hides.
			fws["G"].h.Frame(platform.FrameInfo{})
			fws["G"].h.FocusChanged(true)
			fws["G"].showNoActCnt = 0
			fws["C"].showNoActCnt = 0
			fws["GH"].showNoActCnt = 0
			reversed := false
			onGrandchildDismiss = func() {
				if reversed {
					return
				}
				reversed = true
				p.Activate()
			}
			p.Hide()
			onGrandchildDismiss = nil

			if !reversed {
				t.Fatal("expected grandchild overlay OnDismiss to trigger reversal")
			}
			if !p.Visible() || !c.Visible() || !g.Visible() {
				t.Fatalf("deep reversal must restore P, C, and G: P=%v C=%v G=%v",
					p.Visible(), c.Visible(), g.Visible())
			}
			if fws["G"].showNoActCnt != 1 {
				t.Fatalf("restored grandchild G must receive ShowWithoutActivating x1, got %d", fws["G"].showNoActCnt)
			}
			if hExp.Visible() || gh.Visible() || fws["GH"].showNoActCnt != 0 {
				t.Fatalf("explicitly hidden branch must remain truncated: HExp=%v GH=%v GH.showNoAct=%d",
					hExp.Visible(), gh.Visible(), fws["GH"].showNoActCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_three_level_tree_reverses_inside_grandchild_hide", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "P", Root: Div()})
		defer p.Close()
		c := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "C", Parent: p.win, Root: Div()})
		defer c.Close()
		var onGrandchildDismiss func()
		gOvOpen := NewState(true)
		g := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "G", Parent: c.win,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if gOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gOvOpen.Set(false)
							if onGrandchildDismiss != nil {
								onGrandchildDismiss()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}),
		})
		defer g.Close()
		hExp := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "HExp", Parent: p.win, Root: Div()})
		defer hExp.Close()
		gh := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "GH", Parent: hExp.win, Root: Div()})
		defer gh.Close()
		hExp.win.Hide()

		g.Frame()
		g.SetWindowActive(true)
		reversed := false
		onGrandchildDismiss = func() {
			if reversed {
				return
			}
			reversed = true
			p.win.Activate()
		}
		p.win.Hide()
		onGrandchildDismiss = nil

		if !reversed || !p.win.Visible() || !c.win.Visible() || !g.win.Visible() {
			t.Fatalf("headless deep reversal failed: reversed=%v P=%v C=%v G=%v",
				reversed, p.win.Visible(), c.win.Visible(), g.win.Visible())
		}
		if hExp.win.Visible() || gh.win.Visible() {
			t.Fatalf("headless explicitly hidden branch leaked visibility: HExp=%v GH=%v",
				hExp.win.Visible(), gh.win.Visible())
		}
	})
}

func TestModalCloseSyncPanicAndRequestCloseAborts(t *testing.T) {
	t.Run("real_close_sync_panic_restores_unblocking_flag_and_resyncs", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			panicOnce := true
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if panicOnce && scope == platform.ModalBlockNone {
					panicOnce = false
					panic("real_close_sync_boom")
				}
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				m.Close()
			}()
			if pv != "real_close_sync_boom" {
				t.Fatalf("expected real_close_sync_boom, got %v", pv)
			}
			if m.closed || m.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 {
				t.Fatalf("panicked real close left live modal corrupted: closed=%v flags=%v", m.closed, m.meta.modalFlags)
			}
			if !a.modal.syncDirty() || !p.isModalBlocked() {
				t.Fatalf("live modal M must remain in modal graph after close sync panic: dirty=%v pBlocked=%v",
					a.modal.syncDirty(), p.isModalBlocked())
			}
			// Draining the scheduled safepoint clears dirty and keeps P cleanly blocked until M closes.
			plat.drainPosts()
			if a.modal.syncDirty() || !p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockDirectSheetHost {
				t.Fatalf("safepoint resync after close panic failed: dirty=%v pBlocked=%v scope=%v",
					a.modal.syncDirty(), p.isModalBlocked(), p.platModalBlockScope())
			}
			m.Close()
			if !m.closed || p.isModalBlocked() {
				t.Fatalf("retry close after panic recovery failed: mClosed=%v pBlocked=%v", m.closed, p.isModalBlocked())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_close_sync_panic_restores_unblocking_flag", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		st := NewTextFieldState("hello")
		p := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "P",
			Root: EditableText(EditableTextSpec{State: st, LineLimits: SingleLine()}).ID("ed").Style(imeFieldStyle()),
		})
		defer p.Close()
		p.Frame()
		focusEditableByID(t, p, "ed")
		p.Frame()

		m := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "M", Parent: p.win,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer m.Close()

		// Arm a panic in P's onNeedsFrame hook fired during M.Close() -> syncModalState() -> restoreAfterModalUnblock().
		p.win.active = true
		panicOnce := true
		wakeFn := func() {
			if panicOnce {
				panicOnce = false
				panic("headless_unblock_wake_boom")
			}
		}
		p.win.onNeedsFrame.Store(&wakeFn)
		var pv any
		func() {
			defer func() { pv = recover() }()
			m.Close()
		}()
		p.win.onNeedsFrame.Store(nil)
		if pv != "headless_unblock_wake_boom" {
			t.Fatalf("expected headless_unblock_wake_boom, got %v", pv)
		}
		if m.closed || m.win.closed || m.win.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 {
			t.Fatalf("panicked headless close corrupted modal state: hcClosed=%v winClosed=%v flags=%v",
				m.closed, m.win.closed, m.win.meta.modalFlags)
		}
		if !app.modal.syncDirty() || !p.Blocked() {
			t.Fatalf("live headless modal must remain in modal graph after panic: dirty=%v pBlocked=%v",
				app.modal.syncDirty(), p.Blocked())
		}
		app.syncModalState()
		if app.modal.syncDirty() || !p.Blocked() {
			t.Fatalf("resync after headless close panic failed: dirty=%v pBlocked=%v", app.modal.syncDirty(), p.Blocked())
		}
		m.Close()
		if !m.closed || p.Blocked() {
			t.Fatalf("retry headless close failed: mClosed=%v pBlocked=%v", m.closed, p.Blocked())
		}
	})

	t.Run("headless_request_close_aborts_if_child_close_opens_modal_blocker", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "P", Root: Div()})
		defer p.Close()

		// Pre-create a hidden AppModal Q and activate it from C's OnUnmount during P.RequestClose().
		blocker := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "Q", Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication), Root: Div(),
		})
		defer blocker.Close()
		blocker.win.Hide()

		c := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "C", Parent: p.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					blocker.win.Activate()
				}}
			}),
		})
		defer c.Close()
		c.Frame()

		p.RequestClose()
		if !c.closed {
			t.Fatal("child C should have closed before blocker aborted parent close")
		}
		if p.closed || p.win.closed {
			t.Fatal("headless RequestClose must abort when child close activates a modal blocking parent")
		}
		if p.win.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 {
			t.Fatalf("aborted headless RequestClose leaked flags: %v", p.win.meta.modalFlags)
		}
		if !blocker.win.Visible() || !p.Blocked() {
			t.Fatalf("expected blocker visible and blocking P: visible=%v pBlocked=%v", blocker.win.Visible(), p.Blocked())
		}
		blocker.Close()
		// Direct Close() remains unconditional.
		p.Close()
		if !p.closed {
			t.Fatal("direct headless Close() must remain unconditional")
		}
	})
}

func TestModalInterruptUnblockPreservesHeadlessActive(t *testing.T) {
	app := NewApp()
	defer app.closeApp()

	var p *headlessCore
	dismissCnt := 0
	showOv := NewState(true)
	p = newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "P",
		Root: Func(func(cx *Cx) Element {
			var ov Element
			if showOv.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position:              &Point{X: 10, Y: 10},
					DismissOnOutsideClick: true,
					OnDismiss: func(*Cx) {
						dismissCnt++
						showOv.Set(false)
						for _, c := range p.win.Children() {
							c.Close()
						}
					},
					Content: func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(30).Build())
					},
				})
			}
			return Column(Div(), ov)
		}),
	})
	defer p.Close()
	p.Frame()
	if !p.win.Active() {
		t.Fatal("expected P active before opening modal")
	}

	// Opening M triggers interruptForModalBlock -> OnDismiss -> closes M immediately.
	// P must remain active=true (never deactivated by stale block state) and dismiss once.
	m := newHeadlessCore(corebridge.HeadlessConfig{
		App: app, Title: "M", Parent: p.win,
		Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
	})
	defer m.Close()

	if !m.closed {
		t.Fatal("expected OnDismiss callback to close M")
	}
	if dismissCnt != 1 {
		t.Fatalf("overlay OnDismiss count = %d, want 1", dismissCnt)
	}
	if p.Blocked() || !p.win.Active() {
		t.Fatalf("unblocked headless P must stay active after interrupt callback closes modal: blocked=%v active=%v",
			p.Blocked(), p.win.Active())
	}
}

func TestModalForestDeepChainCycleAndUtilityExitLoop(t *testing.T) {
	t.Run("closing_ancestor_suppresses_modal_focus_restore_to_intermediate_parent", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			if _, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: c, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div()); err != nil {
				t.Fatalf("open M: %v", err)
			}
			fws["C"].activateCnt = 0
			p.Close()
			if fws["C"].activateCnt != 0 {
				t.Fatalf("closing ancestor P must suppress focus restore to intermediate C: C.activateCnt=%d",
					fws["C"].activateCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("deep_chain_exceeding_1024_and_synthetic_cycle_safe", func(t *testing.T) {
		const depth = 1100
		app := NewApp()
		defer app.closeApp()

		chain := make([]*Window, depth)
		for i := range depth {
			w := &Window{app: app}
			if i > 0 {
				w.meta.parent = chain[i-1]
				w.meta.modality = WindowModalityWindow
				w.meta.kind = WindowKindDialog
			}
			chain[i] = w
			app.appendWindow(w)
		}
		root, leaf := chain[0], chain[depth-1]
		if !leaf.isDescendantOf(root) {
			t.Fatalf("isDescendantOf truncated chain of depth %d", depth)
		}
		if !leaf.isAnchoredInDirectNativeSheetOf(root) {
			t.Fatalf("isAnchoredInDirectNativeSheetOf truncated chain of depth %d", depth)
		}
		if got := app.topmostModalTarget(root); got != leaf {
			t.Fatalf("topmostModalTarget truncated chain of depth %d: got %p want %p", depth, got, leaf)
		}
		root.hidden = true
		if !leaf.hasHiddenModalAncestor() {
			t.Fatalf("hasHiddenModalAncestor truncated chain of depth %d", depth)
		}
		root.hidden = false
		root.meta.modalFlags |= winModalClosingTree
		if !leaf.isSelfOrAncestorClosingForModal() {
			t.Fatalf("isSelfOrAncestorClosingForModal truncated chain of depth %d", depth)
		}
		root.meta.modalFlags &^= winModalClosingTree

		// Synthetic cycle must terminate cleanly without hanging.
		a := &Window{app: app, meta: windowMeta{modality: WindowModalityWindow, kind: WindowKindDialog}}
		b := &Window{app: app, meta: windowMeta{parent: a, modality: WindowModalityWindow, kind: WindowKindDialog}}
		a.meta.parent = b
		other := &Window{app: app}
		if a.isDescendantOf(other) || a.hasHiddenModalAncestor() || a.isAnchoredInDirectNativeSheetOf(other) || a.isSelfOrAncestorClosingForModal() {
			t.Fatal("synthetic parent cycle returned unexpected true")
		}
		// Prevent defer app.closeApp() from touching bare synthetic windows.
		app.windows = nil
		app.modal.candidateCount = 0
	})

	t.Run("utility_exit_loop_closes_reopened_utility_and_stops_on_new_primary", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}

		// Case 1: U1's OnClosed opens U2(Utility); closeRemainingUtilityWindows loops and closes U2 as well.
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			p1, err := a.OpenWindow(WindowOptions{Title: "P1"}, Div())
			if err != nil {
				t.Fatalf("open P1: %v", err)
			}
			var u2 *Window
			u1, err := a.OpenWindow(WindowOptions{
				Title: "U1", Kind: WindowKindUtility,
				OnClosed: func() {
					var oerr error
					u2, oerr = a.OpenWindow(WindowOptions{Title: "U2", Kind: WindowKindUtility}, Div())
					if oerr != nil {
						t.Errorf("open U2 in U1.OnClosed: %v", oerr)
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open U1: %v", err)
			}
			p1.Close()
			if !u1.closed || u2 == nil || !u2.closed {
				t.Fatalf("utility exit loop must close utility opened during cleanup: u1=%v u2Nil=%v u2Closed=%v",
					u1.closed, u2 == nil, u2 != nil && u2.closed)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform case 1: %v", err)
		}

		// Case 2: U1's OnClosed opens a new primary window P2; loop halts and leaves U2 open.
		plat2 := newFakeRealPlatform()
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		app2 := NewApp()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			p1, err := a.OpenWindow(WindowOptions{Title: "P1"}, Div())
			if err != nil {
				t.Fatalf("open P1: %v", err)
			}
			var p2 *Window
			u1, err := a.OpenWindow(WindowOptions{
				Title: "U1", Kind: WindowKindUtility,
				OnClosed: func() {
					var oerr error
					p2, oerr = a.OpenWindow(WindowOptions{Title: "P2"}, Div())
					if oerr != nil {
						t.Errorf("open P2 in U1.OnClosed: %v", oerr)
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open U1: %v", err)
			}
			u2, err := a.OpenWindow(WindowOptions{Title: "U2", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open U2: %v", err)
			}
			p1.Close()
			if !u1.closed || p2 == nil || p2.closed || u2.closed {
				t.Fatalf("new primary during utility cleanup must halt closing remaining utilities: u1=%v p2Live=%v u2Closed=%v",
					u1.closed, p2 != nil && !p2.closed, u2.closed)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform case 2: %v", err)
		}
	})
}

type modalFileDialogPlatform struct {
	*fakeRealPlatform
	openCalls     int
	saveCalls     int
	onOpenFiles   func()
	onOpenFilesCB func(func([]string, error))
}

func (p *modalFileDialogPlatform) OpenFiles(_ context.Context, _ platform.OpenOptions, cb func([]string, error)) {
	p.openCalls++
	if p.onOpenFiles != nil {
		p.onOpenFiles()
	}
	if p.onOpenFilesCB != nil {
		p.onOpenFilesCB(cb)
	}
}

func (p *modalFileDialogPlatform) SaveFile(_ context.Context, _ platform.SaveOptions, _ func(string, error)) {
	p.saveCalls++
}

func TestHeadlessHideReversalSyncsModalState(t *testing.T) {
	t.Run("modal_hide_pointer_cancel_reverses_and_reblocks_parent", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "P", Width: 200, Height: 120, Root: Div()})
		defer p.Close()

		var m *headlessCore
		reversed := false
		m = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "M", Parent: p.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed {
						return false
					}
					reversed = true
					// While M is mid-Hide (hidden=true), P is temporarily unblocked and activates;
					// M then immediately reverses its Hide via M.Activate().
					p.win.Activate()
					m.win.Activate()
					return true
				}),
		})
		defer m.Close()

		m.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		m.win.Hide()

		if !reversed {
			t.Fatal("expected OnPointerCancel callback during M.Hide()")
		}
		if !m.win.Visible() || !m.win.Active() {
			t.Fatalf("reversed M must be visible and active: visible=%v active=%v", m.win.Visible(), m.win.Active())
		}
		if !p.Blocked() || p.win.Active() || p.win.meta.modalFlags&winModalBlocked == 0 {
			t.Fatalf("P must be re-blocked and deactivated after M hide reversal: blocked=%v active=%v flags=%v",
				p.Blocked(), p.win.Active(), p.win.meta.modalFlags)
		}
	})

	t.Run("modal_hide_pointer_cancel_reverses_under_new_app_modal", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "P", Width: 200, Height: 120, Root: Div()})
		defer p.Close()

		// Pre-create a hidden AppModal Q and activate it inside OnPointerCancel (during drainPost).
		q := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "Q", Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication),
			Root: Div(),
		})
		defer q.Close()
		q.win.Hide()

		var m *headlessCore
		reversed := false
		m = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "M", Parent: p.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed {
						return false
					}
					reversed = true
					m.win.Activate()
					q.win.Activate()
					return true
				}),
		})
		defer m.Close()

		m.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		m.win.Hide()

		if !reversed || !q.win.Visible() {
			t.Fatalf("expected OnPointerCancel reversal activating Q: reversed=%v qVisible=%v", reversed, q.win.Visible())
		}
		if !m.win.Visible() || !m.Blocked() || m.win.Active() || m.win.meta.modalFlags&winModalBlocked == 0 {
			t.Fatalf("M reversed under AppModal Q must be blocked and inactive: visible=%v blocked=%v active=%v flags=%v",
				m.win.Visible(), m.Blocked(), m.win.Active(), m.win.meta.modalFlags)
		}
		if !q.win.Active() {
			t.Fatal("activated AppModal Q must remain active")
		}
	})
}

func TestModalCloseRequestSafepointFileDialogRaceAndHeadlessRollback(t *testing.T) {
	t.Run("real_close_request_sync_panic_uses_safepoint_without_masking_panic", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}

			calls := 0
			unwinding := false
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if unwinding {
					panic("masked_original_panic")
				}
				if calls == 0 && scope == platform.ModalBlockNone {
					calls++
					unwinding = true
					panic("close_request_sync_boom")
				}
			}

			var pv any
			func() {
				defer func() {
					pv = recover()
					unwinding = false
				}()
				fws["M"].h.CloseRequested()
			}()
			if pv != "close_request_sync_boom" {
				t.Fatalf("handleCloseRequested panic = %v, want close_request_sync_boom (must not be masked)", pv)
			}
			if m.closed || m.meta.modalFlags&(winModalClosingTree|winModalUnblockingForClose) != 0 {
				t.Fatalf("panicked handleCloseRequested left live M corrupted: closed=%v flags=%v", m.closed, m.meta.modalFlags)
			}
			if !a.modal.syncDirty() || !p.isModalBlocked() {
				t.Fatalf("panicked handleCloseRequested must schedule safepoint and keep P blocked: dirty=%v pBlocked=%v",
					a.modal.syncDirty(), p.isModalBlocked())
			}
			plat.drainPosts()
			if a.modal.syncDirty() || !p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockDirectSheetHost {
				t.Fatalf("safepoint recovery after handleCloseRequested panic failed: dirty=%v pBlocked=%v scope=%v",
					a.modal.syncDirty(), p.isModalBlocked(), p.platModalBlockScope())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("file_dialog_reentrant_modal_during_sync_aborts_with_unavailable", func(t *testing.T) {
		basePlat := newFakeRealPlatform()
		plat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var q *Window
			injected := false
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if !injected && scope == platform.ModalBlockDirectSheetHost {
					injected = true
					var qerr error
					q, qerr = a.OpenWindow(WindowOptions{
						Title: "Q", Kind: WindowKindDialog, Modal: WindowModalityApplication,
					}, Div())
					if qerr != nil {
						t.Errorf("open Q during file dialog sync: %v", qerr)
					}
				}
			}

			var gotErr error
			doneCalled := false
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: p}, func(_ []FileHandle, err error) {
				doneCalled = true
				gotErr = err
			})
			basePlat.drainPosts()

			if !injected || q == nil {
				t.Fatalf("expected reentrant Q opened during SetModalBlockScope: injected=%v qNil=%v", injected, q == nil)
			}
			if plat.openCalls != 0 {
				t.Fatalf("backend OpenFiles must not launch after competing modal opened: openCalls=%d", plat.openCalls)
			}
			if len(a.filePanels) != 0 {
				t.Fatalf("aborted file panel leaked entry: len(filePanels)=%d", len(a.filePanels))
			}
			if !doneCalled || !errors.Is(gotErr, ErrUnavailable) {
				t.Fatalf("file dialog result = (called=%v, err=%v), want (true, ErrUnavailable)", doneCalled, gotErr)
			}
			if p.platModalBlockScope() != platform.ModalBlockAppExternal {
				t.Fatalf("P platform scope after abort = %v, want ModalBlockAppExternal", p.platModalBlockScope())
			}
			q.Close()
			if p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockNone {
				t.Fatalf("closing Q must fully unblock P with no stale file panel: blocked=%v scope=%v",
					p.isModalBlocked(), p.platModalBlockScope())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_failed_open_rollback_preserves_utility_and_skips_parent_focus", func(t *testing.T) {
		// (a) Failed primary Headless open must not trigger quitOnLast utility sweep.
		app1 := NewApp()
		defer app1.closeApp()
		app1.quitOnLast = true
		u := newHeadlessCore(corebridge.HeadlessConfig{
			App: app1, Title: "U", Kind: uint8(WindowKindUtility), Root: Div(),
		})
		defer u.Close()
		var pv1 any
		func() {
			defer func() { pv1 = recover() }()
			newHeadlessCore(corebridge.HeadlessConfig{
				App: app1, Title: "BoomPrimary",
				Root: Func(func(*Cx) Element { panic("headless_open_primary_boom") }),
			})
		}()
		if pv1 != "headless_open_primary_boom" {
			t.Fatalf("expected headless_open_primary_boom, got %v", pv1)
		}
		if u.closed || len(app1.windows) != 1 {
			t.Fatalf("failed primary open rollback must preserve Utility U: uClosed=%v wins=%d", u.closed, len(app1.windows))
		}

		// (b) Failed modal child Headless open must not activate inactive parent during unwind.
		app2 := NewApp()
		defer app2.closeApp()
		p := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Title: "P", Root: Div()})
		defer p.Close()
		p.SetWindowActive(false)
		if p.win.Active() {
			t.Fatal("precondition: P must be inactive")
		}
		var pv2 any
		func() {
			defer func() { pv2 = recover() }()
			newHeadlessCore(corebridge.HeadlessConfig{
				App: app2, Title: "BoomModal", Parent: p.win,
				Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
				Root: Func(func(*Cx) Element { panic("headless_open_modal_boom") }),
			})
		}()
		if pv2 != "headless_open_modal_boom" {
			t.Fatalf("expected headless_open_modal_boom, got %v", pv2)
		}
		if p.win.Active() || p.Blocked() {
			t.Fatalf("failed modal open rollback must unblock P without activating it: active=%v blocked=%v",
				p.win.Active(), p.Blocked())
		}
	})

	t.Run("utility_parent_closing_only_primary_child_terminates_cleanly", func(t *testing.T) {
		// Real window path: Utility parent U owns the sole Primary child P with quitOnLast=true.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			u, err := a.OpenWindow(WindowOptions{Title: "U", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open U: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{Title: "P", Parent: u, Kind: WindowKindRegular}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			u.Close()
			if !p.closed || !u.closed || len(a.windows) != 0 {
				t.Fatalf("closing Utility parent with sole primary child failed: pClosed=%v uClosed=%v wins=%d",
					p.closed, u.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// Headless path: identical topology must terminate cleanly without looping.
		appH := NewApp()
		defer appH.closeApp()
		appH.quitOnLast = true
		uH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "UH", Kind: uint8(WindowKindUtility), Root: Div(),
		})
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PH", Parent: uH.win, Kind: uint8(WindowKindRegular), Root: Div(),
		})
		uH.Close()
		if !pH.closed || !uH.closed || len(appH.windows) != 0 {
			t.Fatalf("headless Utility parent close failed: pClosed=%v uClosed=%v wins=%d",
				pH.closed, uH.closed, len(appH.windows))
		}
	})

	t.Run("headless_failed_open_rollback_propagates_to_subtree_and_preserves_original_panic", func(t *testing.T) {
		// (a) Surviving Utility U0 + new Utility U1 whose OnWindowAdded opens a primary child P
		// and a modal child before U1's initial Frame panics: rollback propagates to children,
		// U0 stays alive (no quitOnLast sweep), and inactive parent receives no focus restore.
		app1 := NewApp()
		defer app1.closeApp()
		app1.quitOnLast = true
		u0 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app1, Title: "U0", Kind: uint8(WindowKindUtility), Root: Div(),
		})
		defer u0.Close()
		u0.SetWindowActive(false)

		var childPrimary *headlessCore
		if _, err := corebridge.AppBridge(app1).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				aw, ok := w.(agentWindowHandle)
				if !ok || aw.win == nil || aw.win.meta.title != "U1" || childPrimary != nil {
					return
				}
				childPrimary = newHeadlessCore(corebridge.HeadlessConfig{
					App: app1, Title: "PChild", Parent: aw.win, Kind: uint8(WindowKindRegular), Root: Div(),
				})
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook app1: %v", err)
		}

		var pv1 any
		func() {
			defer func() { pv1 = recover() }()
			newHeadlessCore(corebridge.HeadlessConfig{
				App: app1, Title: "U1", Kind: uint8(WindowKindUtility),
				Root: Func(func(*Cx) Element { panic("u1_construct_boom") }),
			})
		}()
		if pv1 != "u1_construct_boom" {
			t.Fatalf("expected u1_construct_boom, got %v", pv1)
		}
		if childPrimary == nil || !childPrimary.closed {
			t.Fatalf("child primary must be rolled back with U1: nil=%v closed=%v", childPrimary == nil, childPrimary != nil && childPrimary.closed)
		}
		if u0.closed || u0.win.Active() || len(app1.windows) != 1 {
			t.Fatalf("rollback propagation must keep U0 alive and inactive: u0Closed=%v u0Active=%v wins=%d",
				u0.closed, u0.win.Active(), len(app1.windows))
		}

		// (b) Secondary panics in child OnUnmount and root OnWindowRemoved during rollback
		// must NOT mask the original construction panic and must finish cleaning all siblings.
		app2 := NewApp()
		defer app2.closeApp()
		var c1, c2 *headlessCore
		if _, err := corebridge.AppBridge(app2).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				aw, ok := w.(agentWindowHandle)
				if !ok || aw.win == nil || aw.win.meta.title != "U1Panic" || c1 != nil {
					return
				}
				c1 = newHeadlessCore(corebridge.HeadlessConfig{
					App: app2, Title: "C1Boom", Parent: aw.win,
					Root: Mount(func(*InitContext) *orderUnmountComp {
						return &orderUnmountComp{onUnmount: func() { panic("child_unmount_boom") }}
					}),
				})
				c2 = newHeadlessCore(corebridge.HeadlessConfig{
					App: app2, Title: "C2Sibling", Parent: aw.win, Root: Div(),
				})
			},
			onRemoved: func(w any) {
				aw, ok := w.(agentWindowHandle)
				if ok && aw.win != nil && aw.win.meta.title == "U1Panic" {
					panic("root_removed_boom")
				}
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook app2: %v", err)
		}

		var pv2 any
		func() {
			defer func() { pv2 = recover() }()
			newHeadlessCore(corebridge.HeadlessConfig{
				App: app2, Title: "U1Panic", Kind: uint8(WindowKindUtility),
				Root: Func(func(*Cx) Element { panic("original_construct_boom") }),
			})
		}()
		if pv2 != "original_construct_boom" {
			t.Fatalf("rollback masked original panic: got %v, want original_construct_boom", pv2)
		}
		if c1 == nil || !c1.closed || c2 == nil || !c2.closed || len(app2.windows) != 0 {
			t.Fatalf("secondary unmount panic interrupted sibling/root cleanup: c1=%v c2=%v wins=%d",
				c1 != nil && c1.closed, c2 != nil && c2.closed, len(app2.windows))
		}
	})

	t.Run("file_dialog_panic_during_sync_or_launch_uses_safepoint_without_masking", func(t *testing.T) {
		for _, mode := range []string{"sync_panic", "launch_panic"} {
			t.Run(mode, func(t *testing.T) {
				basePlat := newFakeRealPlatform()
				plat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
				gpuBE := &fakeGPUBackend{}
				fws := map[string]*fakeModalScopeWindow{}
				basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := &fakeModalScopeWindow{
						fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
						name:           opts.Title,
					}
					fws[opts.Title] = fw
					return fw, nil
				}

				app := NewApp()
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
					if err != nil {
						t.Fatalf("open P: %v", err)
					}
					unwinding := false
					wantPanic := "fd_" + mode + "_boom"
					if mode == "sync_panic" {
						fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
							if unwinding {
								panic("masked_by_defer_sync")
							}
							if scope == platform.ModalBlockDirectSheetHost {
								unwinding = true
								panic(wantPanic)
							}
						}
					} else {
						fws["P"].onSetScope = func(_ *fakeModalScopeWindow, _ platform.ModalBlockScope) {
							if unwinding {
								panic("masked_by_defer_sync")
							}
						}
						plat.onOpenFiles = func() {
							unwinding = true
							panic(wantPanic)
						}
					}

					var pv any
					func() {
						defer func() {
							pv = recover()
							unwinding = false
						}()
						a.OpenFiles(context.Background(), OpenFileOptions{Parent: p}, func([]FileHandle, error) {})
					}()
					if pv != wantPanic {
						t.Fatalf("%s panic = %v, want %v (must not be masked)", mode, pv, wantPanic)
					}
					if len(a.filePanels) != 0 || !a.modal.syncDirty() {
						t.Fatalf("%s left stale panel or clean sync: panels=%d dirty=%v", mode, len(a.filePanels), a.modal.syncDirty())
					}
					fws["P"].onSetScope = nil
					basePlat.drainPosts()
					if a.modal.syncDirty() || p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockNone {
						t.Fatalf("%s safepoint did not restore P: dirty=%v blocked=%v scope=%v",
							mode, a.modal.syncDirty(), p.isModalBlocked(), p.platModalBlockScope())
					}
					a.Quit()
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform(%s): %v", mode, err)
				}
			})
		}
	})
}

func TestActivateNestedDuringModalSyncMarksDirty(t *testing.T) {
	t.Run("real_window_nested_activate_reblocks_sibling_immediately", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			x, err := a.OpenWindow(WindowOptions{Title: "X"}, Div())
			if err != nil {
				t.Fatalf("open X: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Hidden: true, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}

			var onNDismiss func()
			nOvOpen := NewState(true)
			n, err := a.OpenWindow(WindowOptions{
				Title: "N", Parent: x, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Func(func(cx *Cx) Element {
				var ov Element
				if nOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							nOvOpen.Set(false)
							if onNDismiss != nil {
								onNDismiss()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open N: %v", err)
			}
			fws["N"].h.Frame(platform.FrameInfo{})
			fws["N"].h.FocusChanged(true)

			reactivatedInsideSync := false
			xBlockedRightAfterM := false
			xScopeRightAfterM := platform.ModalBlockNone
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if !reactivatedInsideSync && scope == platform.ModalBlockDirectSheetHost {
					reactivatedInsideSync = true
					// N is hidden inside outer N.Hide() (convergeDepth > 0) while a.modal.syncing() == true.
					n.Activate()
				}
			}
			onNDismiss = func() {
				// Inside N.Hide(), X was unblocked in Phase 1; activating M enters syncModalState()
				// and re-activates N via Window.Activate during Phase 2 on P.
				m.Activate()
				xBlockedRightAfterM = x.isModalBlocked()
				xScopeRightAfterM = x.platModalBlockScope()
			}
			n.Hide()
			onNDismiss = nil
			fws["P"].onSetScope = nil

			if !reactivatedInsideSync {
				t.Fatal("expected N.Activate() to execute inside P.SetModalBlockScope")
			}
			if !xBlockedRightAfterM || xScopeRightAfterM != platform.ModalBlockDirectSheetHost {
				t.Fatalf("X must be re-blocked before M.Activate() returns: blocked=%v scope=%v",
					xBlockedRightAfterM, xScopeRightAfterM)
			}
			if !n.Visible() || !x.isModalBlocked() || x.platModalBlockScope() != platform.ModalBlockDirectSheetHost {
				t.Fatalf("final state mismatch: nVis=%v xBlocked=%v xScope=%v",
					n.Visible(), x.isModalBlocked(), x.platModalBlockScope())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_nested_activate_reblocks_sibling_immediately", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var n *headlessCore
		reactivatedInsideSync := false
		pOvOpen := NewState(true)
		p := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "P", Width: 200, Height: 120,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if pOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							pOvOpen.Set(false)
							if !reactivatedInsideSync && n != nil {
								reactivatedInsideSync = true
								n.win.Activate()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}),
		})
		defer p.Close()

		x := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "X", Width: 200, Height: 120, Root: Div()})
		defer x.Close()

		m := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "M", Parent: p.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow), Root: Div(),
		})
		defer m.Close()
		m.win.Hide()
		p.SetWindowActive(true)
		pOvOpen.Set(true)
		p.Frame()

		var onNDismiss func()
		nOvOpen := NewState(true)
		n = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "N", Parent: x.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if nOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							nOvOpen.Set(false)
							if onNDismiss != nil {
								onNDismiss()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}),
		})
		defer n.Close()
		n.Frame()
		n.SetWindowActive(true)

		xBlockedRightAfterM := false
		xFlagRightAfterM := false
		onNDismiss = func() {
			m.win.Activate()
			xBlockedRightAfterM = x.Blocked()
			xFlagRightAfterM = x.win.meta.modalFlags&winModalBlocked != 0
		}
		n.win.Hide()
		onNDismiss = nil

		if !reactivatedInsideSync {
			t.Fatal("expected N.Activate() to execute inside P overlay OnDismiss during syncModalState")
		}
		if !xBlockedRightAfterM || !xFlagRightAfterM {
			t.Fatalf("headless X must be re-blocked before M.Activate() returns: blocked=%v flag=%v",
				xBlockedRightAfterM, xFlagRightAfterM)
		}
		if !n.win.Visible() || !x.Blocked() || x.win.Active() {
			t.Fatalf("headless final state mismatch: nVis=%v xBlocked=%v xActive=%v",
				n.win.Visible(), x.Blocked(), x.win.Active())
		}
	})
}

func TestModalCloseDeferralRollbackAndHeadlessActivation(t *testing.T) {
	t.Run("parent_close_defers_while_child_is_closing_real_and_headless", func(t *testing.T) {
		// (a) Real 3-level GP -> P -> C: calling GP.Close() while C is closing must not
		// spin; it chains winModalDeferredClose through C -> P -> GP in strict child-first order.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		var closeOrder []string
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			gp, err := a.OpenWindow(WindowOptions{
				Title:    "GP",
				OnClosed: func() { closeOrder = append(closeOrder, "GP") },
			}, Div())
			if err != nil {
				t.Fatalf("open GP: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{
				Title:    "P",
				Parent:   gp,
				OnClosed: func() { closeOrder = append(closeOrder, "P") },
			}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{
				Title:    "C",
				Parent:   p,
				Kind:     WindowKindDialog,
				Modal:    WindowModalityWindow,
				OnClosed: func() { closeOrder = append(closeOrder, "C") },
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}

			triggered := false
			var pReqAllowedDuringChildClose bool
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if !triggered && scope == platform.ModalBlockNone {
					triggered = true
					// While C holds winModalClosingTree, P's close request must veto cleanly,
					// and GP.Close() must defer through C -> P -> GP without spinning.
					pReqAllowedDuringChildClose = fws["P"].h.CloseRequested()
					gp.Close()
				}
			}
			c.Close()

			if !triggered {
				t.Fatal("expected GP.Close() trigger during C's modal unblock sync")
			}
			if pReqAllowedDuringChildClose {
				t.Fatal("P.CloseRequested must veto while direct child C is already closing")
			}
			if !c.closed || !p.closed || !gp.closed || len(a.windows) != 0 {
				t.Fatalf("deferred parent chain did not finish closing: c=%v p=%v gp=%v wins=%d",
					c.closed, p.closed, gp.closed, len(a.windows))
			}
			if want := []string{"C", "P", "GP"}; !slices.Equal(closeOrder, want) {
				t.Fatalf("real deferred close order = %v, want %v", closeOrder, want)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (real deferred chain): %v", err)
		}

		// (b) Real close-request veto on C after P.Close() deferred onto C must still
		// resume P.Close() once C exits winModalClosingTree.
		plat2 := newFakeRealPlatform()
		fws2 := map[string]*fakeModalScopeWindow{}
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws2[opts.Title] = fw
			return fw, nil
		}
		app2 := NewApp()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			var vetoBlocker *Window
			_, err = a.OpenWindow(WindowOptions{
				Title:  "GC",
				Parent: c,
				OnClosed: func() {
					// During C.CloseRequested -> closeChildrenForCloseRequest, C holds
					// winModalClosingTree; call P.Close() (defers onto C) and open an
					// AppModal so C.CloseRequested vetoes cleanly and resumes P.Close().
					p.Close()
					var oerr error
					vetoBlocker, oerr = a.OpenWindow(WindowOptions{
						Title: "Q", Kind: WindowKindDialog, Modal: WindowModalityApplication,
					}, Div())
					if oerr != nil {
						t.Errorf("open Q: %v", oerr)
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open GC: %v", err)
			}
			if allowed := fws2["C"].h.CloseRequested(); allowed {
				t.Fatal("expected C.CloseRequested to veto after Q opened")
			}
			if !c.closed || !p.closed {
				t.Fatalf("aborted C.CloseRequested must resume deferred P.Close(): cClosed=%v pClosed=%v", c.closed, p.closed)
			}
			if vetoBlocker == nil || vetoBlocker.closed {
				t.Fatal("unrelated AppModal Q should remain open")
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (close request abort resume): %v", err)
		}

		// (c) Headless 3-level GP -> P -> C -> GC: during GC unmount (while C holds
		// winModalClosingTree), P.CloseRequest() vetoes and GP.Close() defers through
		// C -> P -> GP in strict child-first order.
		appH := NewApp()
		defer appH.closeApp()
		var hOrder []string
		gpH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GP",
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { hOrder = append(hOrder, "GP") }}
			}),
		})
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "P", Parent: gpH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { hOrder = append(hOrder, "P") }}
			}),
		})
		cH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "C", Parent: pH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { hOrder = append(hOrder, "C") }}
			}),
		})
		var pReqClosedDuringChildClose bool
		gcH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GC", Parent: cH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					hOrder = append(hOrder, "GC")
					pH.RequestClose()
					pReqClosedDuringChildClose = pH.closed
					gpH.win.Close()
				}}
			}),
		})
		cH.Close()
		if pReqClosedDuringChildClose {
			t.Fatal("headless P.CloseRequest must veto while child C is closing")
		}
		if !gcH.closed || !cH.closed || !pH.closed || !gpH.closed || len(appH.windows) != 0 {
			t.Fatalf("headless deferred chain incomplete: gc=%v c=%v p=%v gp=%v wins=%d",
				gcH.closed, cH.closed, pH.closed, gpH.closed, len(appH.windows))
		}
		if want := []string{"GC", "C", "P", "GP"}; !slices.Equal(hOrder, want) {
			t.Fatalf("headless deferred close order = %v, want %v", hOrder, want)
		}

		// (d) Real closeChildrenForCloseRequest vetoes cleanly when sibling C2 enters
		// closing state (approved CloseRequested awaiting native close) during C1.OnClosed.
		plat3 := newFakeRealPlatform()
		fws3 := map[string]*fakeModalScopeWindow{}
		plat3.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat3, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws3[opts.Title] = fw
			return fw, nil
		}
		app3 := NewApp()
		err = app3.runWithPlatform(plat3, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var c2Approved bool
			_, err = a.OpenWindow(WindowOptions{
				Title:  "C1",
				Parent: p,
				OnClosed: func() {
					// Simulate C2's CloseRequested returning true while native close is still pending,
					// placing C2 in winModalUnblockingForClose before P iterates to C2.
					c2Approved = fws3["C2"].h.CloseRequested()
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			if allowed := fws3["P"].h.CloseRequested(); allowed {
				t.Fatal("P.CloseRequested must veto when C2 is already closing inside closeChildrenForCloseRequest")
			}
			if !c2Approved || p.closed || c2.closed {
				t.Fatalf("unexpected state after veto: c2Approved=%v pClosed=%v c2Closed=%v",
					c2Approved, p.closed, c2.closed)
			}
			fws3["C2"].Close()
			if !c2.closed {
				t.Fatal("C2 should close cleanly when native close arrives")
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (closeChildrenForCloseRequest closing sibling): %v", err)
		}

		// (e) Headless closeForCloseRequest -> closeChildrenForHeadlessCloseRequest vetoes
		// when a child unmount opens/activates a modal blocker, and resumes deferred P.Close().
		appH2 := NewApp()
		defer appH2.closeApp()
		pH2 := newHeadlessCore(corebridge.HeadlessConfig{App: appH2, Title: "PH2", Root: Div()})
		cH2 := newHeadlessCore(corebridge.HeadlessConfig{App: appH2, Title: "CH2", Parent: pH2.win, Root: Div()})
		qH2 := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH2, Title: "QH2",
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication),
			Root: Div(),
		})
		defer qH2.Close()
		qH2.win.Hide()
		_ = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH2, Title: "GCH2", Parent: cH2.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					pH2.win.Close()
					qH2.win.Activate()
				}}
			}),
		})
		cH2.RequestClose()
		if !cH2.closed || !pH2.closed || qH2.closed {
			t.Fatalf("headless closeForCloseRequest abort must resume deferred P.Close(): cClosed=%v pClosed=%v qClosed=%v",
				cH2.closed, pH2.closed, qH2.closed)
		}
	})

	t.Run("real_failed_open_rollback_cascades_subtree_unblocks_and_isolates_sync_panic", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		var childWin, grandChildWin *Window
		childClosedCalled := 0
		var armRollbackUnblockPanic func()
		if _, err := corebridge.AppBridge(app).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				aw, ok := w.(agentWindowHandle)
				if !ok || aw.win == nil || aw.win.meta.title != "FailModal" || childWin != nil {
					return
				}
				var oerr error
				childWin, oerr = app.OpenWindow(WindowOptions{
					Title:    "ChildOfFail",
					Parent:   aw.win,
					OnClosed: func() { childClosedCalled++ },
				}, Div())
				if oerr != nil {
					t.Errorf("open ChildOfFail: %v", oerr)
					return
				}
				grandChildWin, oerr = app.OpenWindow(WindowOptions{
					Title:    "GrandChildOfFail",
					Parent:   childWin,
					OnClosed: func() { childClosedCalled++ },
				}, Div())
				if oerr != nil {
					t.Errorf("open GrandChildOfFail: %v", oerr)
					return
				}
				// ChildOfFail's OpenWindow already ran syncModalState() and blocked P;
				// arm P's unblock secondary panic and abort FailModal's OpenWindow.
				if armRollbackUnblockPanic != nil {
					armRollbackUnblockPanic()
				}
				panic("fail_modal_open_primary_boom")
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			util, err := a.OpenWindow(WindowOptions{Title: "Util", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open Util: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}

			// FailModal opens as WindowModal on P, its OnWindowAdded attaches ChildOfFail +
			// GrandChildOfFail (blocking P via syncModalState) and then panics to trigger
			// rollbackFailedOpen(). During rollback, P's unblock SetModalBlockScope(None)
			// throws a secondary panic that must be isolated without masking the primary panic.
			unblockPanics := 0
			armRollbackUnblockPanic = func() {
				if p.platModalBlockScope() != platform.ModalBlockDirectSheetHost {
					t.Errorf("expected P blocked as DirectSheetHost before rollback, got %v", p.platModalBlockScope())
				}
				fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
					if scope == platform.ModalBlockNone {
						unblockPanics++
						panic("rollback_unblock_secondary_boom")
					}
				}
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				_, _ = a.OpenWindow(WindowOptions{
					Title: "FailModal", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
				}, Div())
			}()
			if pv != "fail_modal_open_primary_boom" {
				t.Fatalf("rollbackFailedOpen panic = %v, want fail_modal_open_primary_boom", pv)
			}
			if unblockPanics == 0 {
				t.Fatal("expected secondary panic during rollback unblock sync")
			}
			if childWin == nil || !childWin.closed || grandChildWin == nil || !grandChildWin.closed {
				t.Fatalf("rollbackFailedOpen must cascade to subtree: childClosed=%v grandChildClosed=%v",
					childWin != nil && childWin.closed, grandChildWin != nil && grandChildWin.closed)
			}
			if childClosedCalled != 0 {
				t.Fatalf("rolled-back subtree children must not fire OnClosed: count=%d", childClosedCalled)
			}
			if util.closed || p.closed || len(a.windows) != 2 {
				t.Fatalf("rollbackFailedOpen corrupted surviving windows: utilClosed=%v pClosed=%v wins=%d",
					util.closed, p.closed, len(a.windows))
			}
			if !a.modal.syncDirty() {
				t.Fatal("secondary sync panic during rollback must leave a.modal.syncDirty() and schedule safepoint")
			}
			fws["P"].onSetScope = nil
			plat.drainPosts()
			if a.modal.syncDirty() || p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockNone {
				t.Fatalf("safepoint did not finish unblocking P: dirty=%v blocked=%v scope=%v",
					a.modal.syncDirty(), p.isModalBlocked(), p.platModalBlockScope())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_failed_open_rollback_isolates_modal_sync_panic", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		p := newHeadlessCore(corebridge.HeadlessConfig{App: app, Title: "P", Root: Div()})
		defer p.Close()

		// Attach a sibling window whose overlay OnDismiss panics during rollback's
		// syncModalStateForClose(true), while BoomChild is unwinding its Root panic.
		panicOnBlock := false
		ovOpen := NewState(true)
		sibling := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "Sib", Width: 200, Height: 120,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if ovOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							ovOpen.Set(false)
							if panicOnBlock {
								panic("headless_rollback_sync_secondary_boom")
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}),
		})
		defer sibling.Close()
		sibling.Frame()

		// Pre-create a hidden AppModal that becomes visible inside BoomChild's Root
		// right before BoomChild panics, so rollback's syncModalStateForClose(true)
		// hits Sib's overlay OnDismiss secondary panic right before commitCloseDestroy.
		sideAppModal := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "SideAppModal",
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication),
			Root: Div(),
		})
		defer sideAppModal.Close()
		sideAppModal.win.Hide()
		// Re-arm Sib's overlay while unblocked so SideAppModal activation triggers OnDismiss.
		ovOpen.Set(true)
		sibling.Frame()

		var pv any
		func() {
			defer func() { pv = recover() }()
			newHeadlessCore(corebridge.HeadlessConfig{
				App: app, Title: "BoomChild", Parent: p.win,
				Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
				Root: Func(func(*Cx) Element {
					// Make SideAppModal visible in modal graph without running sync yet;
					// rollback's syncModalStateForClose(true) will then block Sib and trigger
					// the secondary panic, which must be isolated from our primary panic.
					sideAppModal.win.hidden = false
					sibling.win.meta.modalFlags &^= winModalBlocked
					panicOnBlock = true
					panic("headless_primary_construct_boom")
				}),
			})
		}()
		panicOnBlock = false
		if pv != "headless_primary_construct_boom" {
			t.Fatalf("rollback masked primary panic: got %v, want headless_primary_construct_boom", pv)
		}
		for _, w := range app.windows {
			if w.meta.title == "BoomChild" {
				t.Fatal("failed Headless window leaked as zombie in app.windows after rollback sync panic")
			}
		}
		if !app.modal.syncDirty() {
			t.Fatal("secondary syncModalState panic during headless rollback must set app.modal.syncDirty()")
		}
		app.syncModalState()
		if app.modal.syncDirty() {
			t.Fatal("follow-up syncModalState did not clear app.modal.syncDirty()")
		}
	})

	t.Run("headless_hide_activate_reversal_presents_blocked_and_unblocked", func(t *testing.T) {
		// (a) Headless P reverses Hide -> Activate while modal-blocked by M:
		// P becomes visible+blocked+inactive and focuses blocker M at flushNativeLifecycle.
		app1 := NewApp()
		defer app1.closeApp()

		var p1, m1 *headlessCore
		reversed1 := false
		p1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app1, Title: "P1", Width: 200, Height: 120,
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed1 {
						return false
					}
					reversed1 = true
					m1.win.Activate()
					m1.SetWindowActive(false)
					p1.win.Activate()
					return true
				}),
		})
		defer p1.Close()

		m1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app1, Title: "M1", Parent: p1.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div(),
		})
		defer m1.Close()
		m1.win.Hide()
		p1.SetWindowActive(true)

		p1.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		p1.win.Hide()
		if !reversed1 {
			t.Fatal("expected OnPointerCancel reversal with M1")
		}
		if !p1.win.Visible() || !p1.Blocked() || p1.win.Active() {
			t.Fatalf("blocked P1 reversal state mismatch: visible=%v blocked=%v active=%v",
				p1.win.Visible(), p1.Blocked(), p1.win.Active())
		}
		if !m1.win.Active() {
			t.Fatal("blocked P1 reversal must focus modal blocker M1 at outermost flush")
		}

		// (b) Headless P reverses Hide -> Activate while blocked, then closes the blocker
		// in the same callback: outermost flush presents P as visible and active.
		app2 := NewApp()
		defer app2.closeApp()
		var p2, m2 *headlessCore
		reversed2 := false
		p2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app2, Title: "P2", Width: 200, Height: 120,
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed2 {
						return false
					}
					reversed2 = true
					m2.win.Activate()
					p2.win.Activate()
					m2.Close()
					return true
				}),
		})
		defer p2.Close()
		m2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app2, Title: "M2", Parent: p2.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div(),
		})
		defer m2.Close()
		m2.win.Hide()
		p2.SetWindowActive(true)

		p2.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		p2.win.Hide()
		if !reversed2 {
			t.Fatal("expected OnPointerCancel reversal for P2")
		}
		if !p2.win.Visible() || p2.Blocked() || !p2.win.Active() {
			t.Fatalf("unblocked P2 reversal must restore visible+active: visible=%v blocked=%v active=%v",
				p2.win.Visible(), p2.Blocked(), p2.win.Active())
		}
	})
}

type silentClosePanicModalWindow struct {
	*fakeModalScopeWindow
	onClosePanic func()
}

func (w *silentClosePanicModalWindow) Close() {
	if w.onClosePanic != nil {
		w.onClosePanic()
	}
	w.fakeModalScopeWindow.Close()
}

func TestModalDeferredParentClosePanicAndSyncRecovery(t *testing.T) {
	t.Run("headless_owned_app_root_deferred_close_closes_app", func(t *testing.T) {
		// Root owns its App (App: nil -> ownsApp == true). Calling root.Close() while
		// direct child C is closing (inside GC unmount) defers root's close and preserves
		// winModalDeferredCloseOwnedApp so closing root after C also shuts down App.
		root := newHeadlessCore(corebridge.HeadlessConfig{
			Title: "OwnedRoot",
			Root:  Div(),
		})
		app := root.app
		if !root.ownsApp {
			t.Fatal("precondition: root must own its App")
		}
		c := newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "C", Parent: root.win, Root: Div(),
		})
		_ = newHeadlessCore(corebridge.HeadlessConfig{
			App: app, Title: "GC", Parent: c.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					root.Close()
				}}
			}),
		})

		c.Close()
		if !c.closed || !root.closed || len(app.windows) != 0 {
			t.Fatalf("owned root deferred close failed: cClosed=%v rootClosed=%v wins=%d",
				c.closed, root.closed, len(app.windows))
		}
		if app.canAcceptWindow() || app.Post(func() {}) {
			t.Fatal("owned App must be closed and reject Post after deferred root.Close() completes")
		}
	})

	t.Run("child_on_closed_and_on_unmount_panic_still_drains_deferred_parent_and_preserves_panic", func(t *testing.T) {
		// (a) Real window path: P -> C, P.Close() defers while C is closing, then C.OnClosed panics.
		// Original panic must propagate intact while deferred P still closes cleanly.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{
				Title:  "C",
				Parent: p,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
				OnClosed: func() {
					panic("child_on_closed_boom")
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			deferred := false
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if !deferred && scope == platform.ModalBlockNone {
					deferred = true
					p.Close()
				}
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				c.Close()
			}()
			if pv != "child_on_closed_boom" {
				t.Fatalf("real child OnClosed panic = %v, want child_on_closed_boom", pv)
			}
			if !deferred || !c.closed || !p.closed || len(a.windows) != 0 {
				t.Fatalf("deferred P lost after C.OnClosed panic: deferred=%v cClosed=%v pClosed=%v wins=%d",
					deferred, c.closed, p.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// (b) Headless path: P -> C -> GC, P.Close() defers in GC.OnUnmount while C is closing,
		// then C.OnUnmount panics. Original panic propagates and P still closes.
		appH := NewApp()
		defer appH.closeApp()
		pH := newHeadlessCore(corebridge.HeadlessConfig{App: appH, Title: "P", Root: Div()})
		cH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "C", Parent: pH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					panic("child_on_unmount_boom")
				}}
			}),
		})
		_ = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GC", Parent: cH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					pH.win.Close()
				}}
			}),
		})
		var pvH any
		func() {
			defer func() { pvH = recover() }()
			cH.Close()
		}()
		if pvH != "child_on_unmount_boom" {
			t.Fatalf("headless child OnUnmount panic = %v, want child_on_unmount_boom", pvH)
		}
		if !cH.closed || !pH.closed || len(appH.windows) != 0 {
			t.Fatalf("headless deferred P lost after C.OnUnmount panic: cClosed=%v pClosed=%v wins=%d",
				cH.closed, pH.closed, len(appH.windows))
		}
	})

	t.Run("three_level_tree_panic_recovery_leaves_no_stale_deferred_flags", func(t *testing.T) {
		// (a) Real 3-level G -> P -> C: G.Close() defers both P and G during C's close,
		// then C.OnClosed panics. Both P and G drain child-first with zero residual flags.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		var closedOrder []string
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			sib, err := a.OpenWindow(WindowOptions{Title: "Sib"}, Div())
			if err != nil {
				t.Fatalf("open Sib: %v", err)
			}
			g, err := a.OpenWindow(WindowOptions{
				Title:    "G",
				OnClosed: func() { closedOrder = append(closedOrder, "G") },
			}, Div())
			if err != nil {
				t.Fatalf("open G: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{
				Title:    "P",
				Parent:   g,
				OnClosed: func() { closedOrder = append(closedOrder, "P") },
			}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{
				Title:  "C",
				Parent: p,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
				OnClosed: func() {
					closedOrder = append(closedOrder, "C")
					panic("real_three_level_leaf_boom")
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			deferred := false
			var pDeferredBeforeDrain, gDeferredBeforeDrain bool
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if !deferred && scope == platform.ModalBlockNone {
					deferred = true
					g.Close()
					pDeferredBeforeDrain = p.meta.modalFlags&winModalDeferredClose != 0
					gDeferredBeforeDrain = g.meta.modalFlags&winModalDeferredClose != 0
				}
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				c.Close()
			}()
			if pv != "real_three_level_leaf_boom" {
				t.Fatalf("3-level real panic = %v, want real_three_level_leaf_boom", pv)
			}
			if !pDeferredBeforeDrain || !gDeferredBeforeDrain {
				t.Fatalf("expected P and G marked winModalDeferredClose before drain: p=%v g=%v",
					pDeferredBeforeDrain, gDeferredBeforeDrain)
			}
			if !c.closed || !p.closed || !g.closed || sib.closed || len(a.windows) != 1 {
				t.Fatalf("3-level real deferred drain incomplete: c=%v p=%v g=%v sib=%v wins=%d",
					c.closed, p.closed, g.closed, sib.closed, len(a.windows))
			}
			if sib.meta.modalFlags != 0 || a.hasDeferredParentClose() {
				t.Fatalf("3-level real surviving sibling or app kept stale deferred flags: sibFlags=%v hasDeferred=%v",
					sib.meta.modalFlags, a.hasDeferredParentClose())
			}
			if want := []string{"C", "P", "G"}; !slices.Equal(closedOrder, want) {
				t.Fatalf("3-level real close order = %v, want %v", closedOrder, want)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// (b) Headless 3-level G -> P -> C -> GC: G.Close() defers P & G in GC.OnUnmount,
		// then C.OnUnmount panics; P and G drain child-first with zero residual flags on surviving sibling.
		appH := NewApp()
		defer appH.closeApp()
		var hOrder []string
		sibH := newHeadlessCore(corebridge.HeadlessConfig{App: appH, Title: "SibH", Root: Div()})
		defer sibH.Close()
		gH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "G",
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { hOrder = append(hOrder, "G") }}
			}),
		})
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "P", Parent: gH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { hOrder = append(hOrder, "P") }}
			}),
		})
		cH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "C", Parent: pH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					hOrder = append(hOrder, "C")
					panic("headless_three_level_leaf_boom")
				}}
			}),
		})
		var pHDeferredBeforeDrain, gHDeferredBeforeDrain bool
		_ = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GC", Parent: cH.win,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					hOrder = append(hOrder, "GC")
					gH.win.Close()
					pHDeferredBeforeDrain = pH.win.meta.modalFlags&winModalDeferredClose != 0
					gHDeferredBeforeDrain = gH.win.meta.modalFlags&winModalDeferredClose != 0
				}}
			}),
		})
		var pvH any
		func() {
			defer func() { pvH = recover() }()
			cH.Close()
		}()
		if pvH != "headless_three_level_leaf_boom" {
			t.Fatalf("3-level headless panic = %v, want headless_three_level_leaf_boom", pvH)
		}
		if !pHDeferredBeforeDrain || !gHDeferredBeforeDrain {
			t.Fatalf("expected headless P and G marked winModalDeferredClose before drain: p=%v g=%v",
				pHDeferredBeforeDrain, gHDeferredBeforeDrain)
		}
		if !cH.closed || !pH.closed || !gH.closed || sibH.closed || len(appH.windows) != 1 {
			t.Fatalf("3-level headless deferred drain incomplete: c=%v p=%v g=%v sib=%v wins=%d",
				cH.closed, pH.closed, gH.closed, sibH.closed, len(appH.windows))
		}
		if sibH.win.meta.modalFlags != 0 || appH.hasDeferredParentClose() {
			t.Fatalf("3-level headless surviving sibling or app kept stale deferred flags: sibFlags=%v hasDeferred=%v",
				sibH.win.meta.modalFlags, appH.hasDeferredParentClose())
		}
		if want := []string{"GC", "C", "P", "G"}; !slices.Equal(hOrder, want) {
			t.Fatalf("3-level headless close order = %v, want %v", hOrder, want)
		}
	})

	t.Run("real_rollback_failed_open_fallback_destroy_drains_deferred_parent", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var pWin *Window
		fallbackClosedInvoked := false
		parentDeferredTriggered := false

		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			base := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			if opts.Title == "FailChild" {
				return &silentClosePanicModalWindow{
					fakeModalScopeWindow: base,
					onClosePanic: func() {
						// Abort pw.Close() BEFORE calling h.Closed() so rollbackFailedOpen
						// must execute the fallback destroyCore(deferModalPostClose: true, rollback: true)
						// and still drain deferred P at rollback exit.
						fallbackClosedInvoked = true
						panic("fail_child_pw_close_abort")
					},
				}, nil
			}
			if opts.Title == "SubOfFail" {
				base.onClose = func(*fakeModalScopeWindow) {
					if !parentDeferredTriggered && pWin != nil {
						parentDeferredTriggered = true
						// FailChild holds winModalClosingTree inside rollbackFailedOpen's
						// closeChildrenPostOrder(true), so P.Close() marks P deferred.
						pWin.Close()
					}
				}
			}
			return base, nil
		}

		app := NewApp()
		var subWin *Window
		if _, err := corebridge.AppBridge(app).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				aw, ok := w.(agentWindowHandle)
				if !ok || aw.win == nil || aw.win.meta.title != "FailChild" || subWin != nil {
					return
				}
				var oerr error
				subWin, oerr = app.OpenWindow(WindowOptions{Title: "SubOfFail", Parent: aw.win}, Div())
				if oerr != nil {
					t.Errorf("open SubOfFail: %v", oerr)
					return
				}
				panic("fail_child_primary_open_boom")
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var oerr error
			pWin, oerr = a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if oerr != nil {
				t.Fatalf("open P: %v", oerr)
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Title: "FailChild", Parent: pWin}, Div())
			}()
			if pv != "fail_child_primary_open_boom" {
				t.Fatalf("rollbackFailedOpen panic = %v, want fail_child_primary_open_boom", pv)
			}
			if !fallbackClosedInvoked || !parentDeferredTriggered {
				t.Fatalf("expected fallback destroy + deferred P trigger: fallback=%v triggered=%v",
					fallbackClosedInvoked, parentDeferredTriggered)
			}
			if subWin == nil || !subWin.closed || !pWin.closed || len(a.windows) != 0 {
				t.Fatalf("fallback destroyCore failed to drain deferred P: subClosed=%v pClosed=%v wins=%d",
					subWin != nil && subWin.closed, pWin.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_hide_activate_deactivate_reversal_and_hidden_child_defer_activation", func(t *testing.T) {
		// (a) M reverses Hide -> Activate -> SetWindowActive(false): M stays visible+inactive
		// and modal sync still runs to re-block parent P.
		app1 := NewApp()
		defer app1.closeApp()
		p1 := newHeadlessCore(corebridge.HeadlessConfig{App: app1, Title: "P1", Width: 200, Height: 120, Root: Div()})
		defer p1.Close()

		var m1 *headlessCore
		reversed := false
		m1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app1, Title: "M1", Parent: p1.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed {
						return false
					}
					reversed = true
					p1.win.Activate()
					m1.win.Activate()
					m1.SetWindowActive(false)
					return true
				}),
		})
		defer m1.Close()

		m1.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		m1.win.Hide()
		if !reversed {
			t.Fatal("expected Hide -> Activate -> SetWindowActive(false) callback")
		}
		if !m1.win.Visible() || m1.win.Active() {
			t.Fatalf("M1 must remain visible and inactive: visible=%v active=%v", m1.win.Visible(), m1.win.Active())
		}
		if !p1.Blocked() || p1.win.Active() || p1.win.meta.modalFlags&winModalBlocked == 0 {
			t.Fatalf("P1 must be re-blocked after M1 Hide->Activate->SetWindowActive(false): blocked=%v active=%v flags=%v",
				p1.Blocked(), p1.win.Active(), p1.win.meta.modalFlags)
		}

		// (b) Parent P with hidden-by-parent modal child M reverses Hide -> Activate at
		// lifeDepth == 0 (inside OnPointerCancel during drainPost): P defers activation
		// until flushNativeLifecycle restores M so P never flickers Active(true).
		app2 := NewApp()
		defer app2.closeApp()
		var p2 *headlessCore
		var m2 *headlessCore
		var p2ActiveEvents []bool
		reversed2 := false
		p2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app2, Title: "P2", Width: 200, Height: 120,
			Root: Div().
				Style(NewStyle().Width(200).Height(120).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown {
						return true
					}
					if ev.Phase != PointerCancel || reversed2 {
						return false
					}
					reversed2 = true
					// Simulate modal child M already marked hidden-by-parent while P2 reverses Hide.
					m2.win.meta.modalFlags |= winModalHiddenByParent
					p2.win.Activate()
					return true
				}),
		})
		defer p2.Close()
		p2.win.meta.onActiveChange = func(_ *Cx, active bool) {
			p2ActiveEvents = append(p2ActiveEvents, active)
		}
		m2 = newHeadlessCore(corebridge.HeadlessConfig{
			App: app2, Title: "M2", Parent: p2.win, Width: 200, Height: 120,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			Root: Div(),
		})
		defer m2.Close()
		m2.win.Hide()
		p2.SetWindowActive(true)
		p2ActiveEvents = nil

		p2.win.sendPointer(PointerEvent{
			Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID,
			Button: PointerButtonPrimary, Buttons: PointerButtonsPrimary,
			Position: Point{X: 20, Y: 20},
		})
		p2.win.Hide()
		if !reversed2 {
			t.Fatal("expected OnPointerCancel reversal for P2 with hidden-by-parent M2")
		}
		if slices.Contains(p2ActiveEvents, true) {
			t.Fatalf("P2 flickered Active(true) before hidden-by-parent modal M2 restored: events=%v", p2ActiveEvents)
		}
		if !p2.win.Visible() || !p2.Blocked() || p2.win.Active() || !m2.win.Visible() || !m2.win.Active() {
			t.Fatalf("final state mismatch: p2(vis=%v blk=%v act=%v) m2(vis=%v act=%v)",
				p2.win.Visible(), p2.Blocked(), p2.win.Active(), m2.win.Visible(), m2.win.Active())
		}
	})

	t.Run("window_hide_and_file_panel_done_sync_panic_preserve_native_hide_delivery_and_safepoint", func(t *testing.T) {
		// (a) Window.Hide() when syncModalState panics must still flush native pw.Hide(),
		// schedule safepoint self-healing, and rethrow the sync panic.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if scope == platform.ModalBlockNone {
					panic("hide_sync_modal_boom")
				}
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				m.Hide()
			}()
			if pv != "hide_sync_modal_boom" {
				t.Fatalf("Window.Hide panic = %v, want hide_sync_modal_boom", pv)
			}
			// Zero-callback unwind contract: syncModalState panic suppresses native Hide on
			// the unwind stack and hands off native visibility + modal sync to safepoint.
			if m.Visible() || fws["M"].hideCnt != 0 {
				t.Fatalf("unwind must not invoke native Hide on syncModalState panic: visible=%v hideCnt=%d",
					m.Visible(), fws["M"].hideCnt)
			}
			if !a.modal.syncDirty() || !a.modal.reconcileDirty() || !a.modal.safepointSched() {
				t.Fatalf("syncModalState panic must schedule safepoint: syncDirty=%v recDirty=%v scheduled=%v",
					a.modal.syncDirty(), a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			fws["P"].onSetScope = nil
			plat.drainPosts()
			if fws["M"].hideCnt != 1 || !m.ime.nativeHidden {
				t.Fatalf("safepoint did not flush native Hide for M: hideCnt=%d nativeHidden=%v",
					fws["M"].hideCnt, m.ime.nativeHidden)
			}
			if a.modal.syncDirty() || a.modal.reconcileDirty() || p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockNone {
				t.Fatalf("safepoint did not unblock P after Hide sync panic: syncDirty=%v recDirty=%v blocked=%v scope=%v",
					a.modal.syncDirty(), a.modal.reconcileDirty(), p.isModalBlocked(), p.platModalBlockScope())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform (Hide sync panic): %v", err)
		}

		// (b) onFilePanelPlatformDoneOnUI when syncModalState panics must still detach
		// the file panel, deliver the result (both success handle and error paths),
		// schedule safepoint self-healing, and rethrow the sync panic.
		samplePath := filepath.Join(t.TempDir(), "picked.txt")
		for _, tc := range []struct {
			name     string
			paths    []string
			cbErr    error
			wantFile bool
			wantErr  error
		}{
			{name: "success_delivery", paths: []string{samplePath}, wantFile: true},
			{name: "error_delivery", cbErr: ErrUnavailable, wantErr: ErrUnavailable},
		} {
			t.Run(tc.name, func(t *testing.T) {
				basePlat := newFakeRealPlatform()
				fdPlat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
				fwsFD := map[string]*fakeModalScopeWindow{}
				basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw := &fakeModalScopeWindow{
						fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
						name:           opts.Title,
					}
					fwsFD[opts.Title] = fw
					return fw, nil
				}
				var pendingCB func([]string, error)
				fdPlat.onOpenFilesCB = func(cb func([]string, error)) {
					pendingCB = cb
				}

				appFD := NewApp()
				err := appFD.runWithPlatform(fdPlat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
					if err != nil {
						t.Fatalf("open P: %v", err)
					}
					var gotFiles []FileHandle
					var gotErr error
					doneCalled := false
					a.OpenFiles(context.Background(), OpenFileOptions{Parent: p}, func(files []FileHandle, err error) {
						doneCalled = true
						gotFiles = files
						gotErr = err
					})
					if pendingCB == nil {
						t.Fatal("expected OpenFiles platform callback")
					}
					fwsFD["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
						if scope == platform.ModalBlockNone {
							panic("file_panel_done_sync_boom")
						}
					}
					pendingCB(tc.paths, tc.cbErr)
					var pv any
					func() {
						defer func() { pv = recover() }()
						basePlat.drainPosts()
					}()
					if pv != "file_panel_done_sync_boom" {
						t.Fatalf("%s panic = %v, want file_panel_done_sync_boom", tc.name, pv)
					}
					if len(a.filePanels) != 0 || !doneCalled {
						t.Fatalf("%s file panel detach/delivery failed: panels=%d done=%v", tc.name, len(a.filePanels), doneCalled)
					}
					if tc.wantFile {
						if gotErr != nil || len(gotFiles) != 1 {
							t.Fatalf("%s result = (files=%d err=%v), want 1 file and nil err", tc.name, len(gotFiles), gotErr)
						}
						_ = gotFiles[0].Close()
					} else if !errors.Is(gotErr, tc.wantErr) {
						t.Fatalf("%s err = %v, want %v", tc.name, gotErr, tc.wantErr)
					}
					if !a.modal.syncDirty() || !a.modal.safepointSched() {
						t.Fatalf("%s safepoint not scheduled: dirty=%v scheduled=%v", tc.name, a.modal.syncDirty(), a.modal.safepointSched())
					}
					fwsFD["P"].onSetScope = nil
					basePlat.drainPosts()
					if a.modal.syncDirty() || p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockNone {
						t.Fatalf("%s safepoint did not unblock P: dirty=%v blocked=%v scope=%v",
							tc.name, a.modal.syncDirty(), p.isModalBlocked(), p.platModalBlockScope())
					}
					a.Quit()
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform(%s): %v", tc.name, err)
				}
			})
		}
	})
}

func TestModalHidePanicDeferredRestoreAndUtilitySafepoint(t *testing.T) {
	t.Run("parent_hide_child_panic_still_hides_sibling_syncs_and_flushes_native_hide", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c1OvOpen := NewState(true)
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p}, Func(func(cx *Cx) Element {
				var ov Element
				if c1OvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							c1OvOpen.Set(false)
							panic("c1_hide_dismiss_boom")
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			fws["C1"].h.Frame(platform.FrameInfo{})
			fws["C1"].h.FocusChanged(true)

			c2, err := a.OpenWindow(WindowOptions{
				Title: "C2", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Hide()
			}()
			if pv != "c1_hide_dismiss_boom" {
				t.Fatalf("P.Hide() panic = %v, want c1_hide_dismiss_boom", pv)
			}
			// Zero-callback unwind contract: first child panic halts sibling traversal and
			// native Hide dispatch immediately, scheduling App safepoint to finish convergence.
			if c1.Visible() || fws["C1"].hideCnt != 0 || !c2.Visible() || fws["C2"].hideCnt != 0 || p.Visible() || fws["P"].hideCnt != 0 {
				t.Fatalf("unwind must perform zero secondary callbacks and zero native Hide: C1(vis=%v,hide=%d) C2(vis=%v,hide=%d) P(vis=%v,hide=%d)",
					c1.Visible(), fws["C1"].hideCnt, c2.Visible(), fws["C2"].hideCnt, p.Visible(), fws["P"].hideCnt)
			}
			if !a.modal.reconcileDirty() || !a.modal.safepointSched() {
				t.Fatalf("P.Hide panic must schedule safepoint reconciliation: recDirty=%v sched=%v",
					a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			plat.drainPosts()
			if c1.Visible() || fws["C1"].hideCnt != 1 {
				t.Fatalf("safepoint did not flush native Hide for panicking child C1: visible=%v hideCnt=%d",
					c1.Visible(), fws["C1"].hideCnt)
			}
			if c2.Visible() || fws["C2"].hideCnt != 1 || c2.meta.modalFlags&winModalHiddenByParent == 0 {
				t.Fatalf("safepoint did not symmetrically hide sibling child C2: visible=%v hideCnt=%d flags=%v",
					c2.Visible(), fws["C2"].hideCnt, c2.meta.modalFlags)
			}
			if p.Visible() || fws["P"].hideCnt != 1 || p.isModalBlocked() || a.modal.reconcileDirty() || a.modal.syncDirty() {
				t.Fatalf("safepoint did not finish syncModalState and native Hide for P: visible=%v hideCnt=%d blocked=%v rec=%v sync=%v",
					p.Visible(), fws["P"].hideCnt, p.isModalBlocked(), a.modal.reconcileDirty(), a.modal.syncDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("deferred_parent_close_panic_restores_flags_and_safepoint_reschedules", func(t *testing.T) {
		// (a) Headless ownsApp root deferred close: root.Close() defers while child C1 is
		// closing (setting winModalDeferredClose | winModalDeferredCloseOwnedApp). When
		// drainDeferredParentCloses later invokes root.Close(), syncModalState panics before
		// root commits close; both closeDeferredParent and win.closeSelf defers must restore
		// winModalDeferredClose | winModalDeferredCloseOwnedApp so a follow-up drain closes
		// root AND shuts down its owned App.
		root := newHeadlessCore(corebridge.HeadlessConfig{
			Title:                "OwnedRootRetry",
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		appH := root.app
		sibOvOpen := NewState(true)
		panicSyncOnRootClose := false
		sib := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "Sib", Width: 200, Height: 120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if sibOvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							if panicSyncOnRootClose {
								panic("deferred_owned_root_retry_boom")
							}
							sibOvOpen.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}),
		})
		var qModal, c1, gc1 *headlessCore
		t.Cleanup(func() {
			for _, hc := range []*headlessCore{root, sib, qModal, c1, gc1} {
				if hc != nil && hc.win != nil && hc.win.pipeline != nil && hc.win.pipeline.lastVerifyErr != nil {
					t.Errorf("headless %q recorded sticky incremental verify error: %v", hc.win.Title(), hc.win.pipeline.lastVerifyErr)
				}
			}
		})
		sib.Frame()
		if err := sib.VerifyIncremental(); err != nil {
			t.Fatalf("sib VerifyIncremental before modal close: %v", err)
		}
		qModal = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "QModal",
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityApplication),
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		qModal.win.Hide()
		sibOvOpen.Set(true)
		sib.Frame()

		c1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "C1", Parent: root.win,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		gc1 = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GC1", Parent: c1.win,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() {
					root.Close()
					// Arm an un-synced modal block on Sib so root.Close()'s syncModalState
					// panics before commitCloseDestroy (both in normal drain and safe fallback).
					qModal.win.hidden = false
					sib.win.meta.modalFlags &^= winModalBlocked
					panicSyncOnRootClose = true
				}}
			}),
		})

		var pvH any
		func() {
			defer func() { pvH = recover() }()
			c1.Close()
		}()
		panicSyncOnRootClose = false
		if pvH != "deferred_owned_root_retry_boom" {
			t.Fatalf("first deferred close panic = %v, want deferred_owned_root_retry_boom", pvH)
		}
		if root.closed {
			t.Fatal("precondition: root must remain open when syncModalState panics before commit")
		}
		wantFlags := winModalDeferredClose | winModalDeferredCloseOwnedApp
		if root.win.meta.modalFlags&wantFlags != wantFlags {
			t.Fatalf("failed deferred close lost root flags: got %v, want %v set", root.win.meta.modalFlags, wantFlags)
		}
		if !appH.modal.safepointSched() {
			t.Fatal("expected safepoint scheduled after failed deferred close")
		}
		appH.drainDeferredParentCloses()
		if !root.closed || len(appH.windows) != 0 || appH.canAcceptWindow() {
			t.Fatalf("retry drain did not close owned root and App: rootClosed=%v wins=%d canAccept=%v",
				root.closed, len(appH.windows), appH.canAcceptWindow())
		}

		// (b) Real window safepoint callback: when drainDeferredParentCloses panics inside
		// scheduleModalSyncSafepoint's Post callback, its defer restores winModalDeferredClose
		// AND reschedules the safepoint so the next drain completes closing P.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		appR := NewApp()
		err := appR.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			cPanics := 1
			_, err = a.OpenWindow(WindowOptions{
				Title: "C2", Parent: p,
				OnClosed: func() {
					if cPanics > 0 {
						cPanics--
						panic("safepoint_c2_close_boom")
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			p.meta.modalFlags |= winModalDeferredClose
			// First safepoint panics on C2.OnClosed before P closes; P keeps winModalDeferredClose
			// and safepoint's defer reschedules itself.
			a.scheduleModalSyncSafepoint()
			var pvSP any
			func() {
				defer func() { pvSP = recover() }()
				plat.drainPosts()
			}()
			if pvSP != "safepoint_c2_close_boom" {
				t.Fatalf("safepoint panic = %v, want safepoint_c2_close_boom", pvSP)
			}
			if p.closed || p.meta.modalFlags&winModalDeferredClose == 0 || !a.modal.safepointSched() {
				t.Fatalf("safepoint panic failed to preserve deferred flag and reschedule: pClosed=%v flags=%v scheduled=%v",
					p.closed, p.meta.modalFlags, a.modal.safepointSched())
			}
			plat.drainPosts()
			if !p.closed || len(a.windows) != 0 {
				t.Fatalf("rescheduled safepoint did not finish closing P: pClosed=%v wins=%d", p.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("deferred_close_parent_rejected_as_closing_across_open_file_dialog_request_and_focus", func(t *testing.T) {
		basePlat := newFakeRealPlatform()
		fdPlat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		var pendingCB func([]string, error)
		fdPlat.onOpenFilesCB = func(cb func([]string, error)) {
			pendingCB = cb
		}

		samplePath := filepath.Join(t.TempDir(), "deferred-parent.txt")
		app := NewApp()
		err := app.runWithPlatform(fdPlat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var inFlightErr error
			inFlightDone := false
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: p}, func(_ []FileHandle, err error) {
				inFlightDone = true
				inFlightErr = err
			})
			if pendingCB == nil {
				t.Fatal("expected in-flight OpenFiles callback")
			}

			c, err := a.OpenWindow(WindowOptions{
				Title: "C", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}

			var (
				wasClosing       bool
				wasActiveClosing bool
				openChildErr     error
				closeReqAllowed  bool
				secondFDErr      error
				secondFDDone     bool
			)
			checked := false
			fws["P"].activateCnt = 0
			_, err = a.OpenWindow(WindowOptions{
				Title:  "GC",
				Parent: c,
				OnClosed: func() {
					checked = true
					p.Close()
					wasClosing = p.isClosingForModal()
					wasActiveClosing = p.isActivelyClosingForModal()
					_, openChildErr = a.OpenWindow(WindowOptions{Title: "LateChild", Parent: p}, Div())
					closeReqAllowed = fws["P"].h.CloseRequested()
					a.OpenFiles(context.Background(), OpenFileOptions{Parent: p}, func(_ []FileHandle, err error) {
						secondFDDone = true
						secondFDErr = err
					})
					pendingCB([]string{samplePath}, nil)
					basePlat.drainPosts()
				},
			}, Div())
			if err != nil {
				t.Fatalf("open GC: %v", err)
			}

			c.Close()
			basePlat.drainPosts()

			if !checked {
				t.Fatal("expected GC.OnClosed checks while C held winModalClosingTree")
			}
			if !wasClosing || wasActiveClosing {
				t.Fatalf("deferred parent predicate mismatch: isClosing=%v isActivelyClosing=%v, want true/false",
					wasClosing, wasActiveClosing)
			}
			if !errors.Is(openChildErr, errInvalidWindowParent) {
				t.Fatalf("OpenWindow on deferred parent err = %v, want errInvalidWindowParent", openChildErr)
			}
			if closeReqAllowed {
				t.Fatal("CloseRequested on deferred parent must be rejected")
			}
			if !secondFDDone || !errors.Is(secondFDErr, ErrInvalidInput) {
				t.Fatalf("new OpenFiles on deferred parent = (done=%v, err=%v), want (true, ErrInvalidInput)", secondFDDone, secondFDErr)
			}
			if !inFlightDone || !errors.Is(inFlightErr, ErrCanceled) {
				t.Fatalf("in-flight OpenFiles on deferred parent = (done=%v, err=%v), want (true, ErrCanceled)", inFlightDone, inFlightErr)
			}
			if fws["P"].activateCnt != 0 {
				t.Fatalf("deferred parent P unexpectedly received modal focus restore: activateCnt=%d", fws["P"].activateCnt)
			}
			if !p.closed || !c.closed || len(a.windows) != 0 {
				t.Fatalf("deferred parent P did not finish closing: pClosed=%v cClosed=%v wins=%d", p.closed, c.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("quit_on_last_sync_panic_schedules_pending_utility_close_safepoint", func(t *testing.T) {
		// (a) Real window path: closing sole primary P panics in P.OnClosed (skipping
		// synchronous closeRemainingUtilityWindows); utilityClosePending safepoint closes U.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		appR := NewApp()
		err := appR.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			p, err := a.OpenWindow(WindowOptions{
				Title:    "P",
				OnClosed: func() { panic("real_primary_on_closed_boom") },
			}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			u, err := a.OpenWindow(WindowOptions{Title: "U", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open U: %v", err)
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Close()
			}()
			if pv != "real_primary_on_closed_boom" {
				t.Fatalf("real P.Close panic = %v, want real_primary_on_closed_boom", pv)
			}
			if !p.closed || u.closed || a.modal.utilityClose != utilityClosePending || !a.modal.safepointSched() {
				t.Fatalf("real quitOnLast panic did not schedule utilityClosePending: pClosed=%v uClosed=%v phase=%v scheduled=%v",
					p.closed, u.closed, a.modal.utilityClose, a.modal.safepointSched())
			}
			plat.drainPosts()
			if a.modal.utilityClose != utilityCloseIdle || !u.closed || len(a.windows) != 0 {
				t.Fatalf("safepoint did not close remaining utility U: phase=%v uClosed=%v wins=%d",
					a.modal.utilityClose, u.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// (b) Headless path: closing sole primary P panics in OnUnmount (skipping synchronous
		// closeRemainingUtilityWindows); utilityClosePending safepoint closes U.
		appH := NewApp()
		defer appH.closeApp()
		appH.quitOnLast = true
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PH",
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { panic("headless_primary_unmount_boom") }}
			}),
		})
		uH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "UH", Kind: uint8(WindowKindUtility),
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		t.Cleanup(func() {
			for _, hc := range []*headlessCore{pH, uH} {
				if hc != nil && hc.win != nil && hc.win.pipeline != nil && hc.win.pipeline.lastVerifyErr != nil {
					t.Errorf("headless %q recorded sticky incremental verify error: %v", hc.win.Title(), hc.win.pipeline.lastVerifyErr)
				}
			}
		})
		var pvH any
		func() {
			defer func() { pvH = recover() }()
			pH.Close()
		}()
		if pvH != "headless_primary_unmount_boom" {
			t.Fatalf("headless P.Close panic = %v, want headless_primary_unmount_boom", pvH)
		}
		if !pH.closed || uH.closed || appH.modal.utilityClose != utilityClosePending || !appH.modal.safepointSched() {
			t.Fatalf("headless quitOnLast panic did not schedule utilityClosePending: pClosed=%v uClosed=%v phase=%v scheduled=%v",
				pH.closed, uH.closed, appH.modal.utilityClose, appH.modal.safepointSched())
		}
		uH.Frame()
		if appH.modal.utilityClose != utilityCloseIdle || !uH.closed || len(appH.windows) != 0 {
			t.Fatalf("headless safepoint did not close remaining utility UH: phase=%v uClosed=%v wins=%d",
				appH.modal.utilityClose, uH.closed, len(appH.windows))
		}
	})

	t.Run("parent_hide_reversed_visible_before_panic_restores_child_and_flushes_native_reveal", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var p *Window
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c1OvOpen := NewState(true)
			c1Panicked := false
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p}, Func(func(cx *Cx) Element {
				var ov Element
				if c1OvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							c1OvOpen.Set(false)
							if !c1Panicked {
								c1Panicked = true
								p.Activate()
								panic("c1_reverse_p_visible_boom")
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			fws["C1"].h.Frame(platform.FrameInfo{})
			fws["C1"].h.FocusChanged(true)

			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			fws["P"].activateCnt = 0
			fws["P"].hideCnt = 0
			fws["C1"].showNoActCnt = 0

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Hide()
			}()
			if pv != "c1_reverse_p_visible_boom" {
				t.Fatalf("P.Hide() panic = %v, want c1_reverse_p_visible_boom", pv)
			}
			// Zero-callback unwind contract: no native calls or child restoration happen on
			// the panic unwind stack; safepoint reconciles P and C1 on the next tick.
			if !p.Visible() || fws["P"].hideCnt != 0 || fws["P"].activateCnt != 0 || c1.Visible() || !c2.Visible() || !a.modal.safepointSched() {
				t.Fatalf("unwind state mismatch: P(vis=%v,hide=%d,act=%d) C1.vis=%v C2.vis=%v sched=%v",
					p.Visible(), fws["P"].hideCnt, fws["P"].activateCnt, c1.Visible(), c2.Visible(), a.modal.safepointSched())
			}
			plat.drainPosts()
			if !p.Visible() || fws["P"].hideCnt != 0 || a.modal.syncDirty() || a.modal.reconcileDirty() {
				t.Fatalf("safepoint did not settle reversed P: vis=%v hide=%d syncDirty=%v recDirty=%v",
					p.Visible(), fws["P"].hideCnt, a.modal.syncDirty(), a.modal.reconcileDirty())
			}
			if !c1.Visible() || c1.meta.modalFlags&winModalHiddenByParent != 0 || c1.ime.nativeHidden {
				t.Fatalf("safepoint did not restore already-hidden child C1: vis=%v flags=%v nativeHidden=%v",
					c1.Visible(), c1.meta.modalFlags, c1.ime.nativeHidden)
			}
			if !c2.Visible() || c2.meta.modalFlags&winModalHiddenByParent != 0 {
				t.Fatalf("sibling C2 must remain visible without hiddenByParent: vis=%v flags=%v",
					c2.Visible(), c2.meta.modalFlags)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("activate_and_lifecycle_visibility_reversal_panic_flushes_native_hide", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// (a) Activate reversal: hidden W.Activate() -> postEvent calls W.Hide() then panics ->
			// zero native calls on unwind; safepoint reconciles clean hidden state.
			wAct, err := a.OpenWindow(WindowOptions{Title: "WAct"}, Div())
			if err != nil {
				t.Fatalf("open WAct: %v", err)
			}
			wAct.Hide()
			fws["WAct"].hideCnt = 0
			fws["WAct"].activateCnt = 0
			fws["WAct"].showNoActCnt = 0
			wAct.pipeline.enqueuePostEvent(func() {
				wAct.Hide()
				panic("activate_reverses_to_hide_boom")
			})
			var pvAct any
			func() {
				defer func() { pvAct = recover() }()
				wAct.Activate()
			}()
			if pvAct != "activate_reverses_to_hide_boom" {
				t.Fatalf("WAct.Activate panic = %v, want activate_reverses_to_hide_boom", pvAct)
			}
			if wAct.Visible() || fws["WAct"].hideCnt != 0 || fws["WAct"].activateCnt != 0 || fws["WAct"].showNoActCnt != 0 || wAct.ime.pendingActivate {
				t.Fatalf("WAct unwind must do zero native calls and clear pendingActivate: vis=%v hide=%d act=%d showNoAct=%d pendAct=%v",
					wAct.Visible(), fws["WAct"].hideCnt, fws["WAct"].activateCnt, fws["WAct"].showNoActCnt, wAct.ime.pendingActivate)
			}
			plat.drainPosts()
			if wAct.Visible() || !wAct.ime.nativeHidden || a.modal.reconcileDirty() {
				t.Fatalf("WAct safepoint settle failed: vis=%v nativeHidden=%v recDirty=%v",
					wAct.Visible(), wAct.ime.nativeHidden, a.modal.reconcileDirty())
			}

			// (b) Outer lifecycle OnActiveChange reversal: visible WLife gets FocusChanged(false) ->
			// OnActiveChange calls WLife.Hide() then panics -> unwind emits zero native Hide;
			// safepoint flushes native Hide x1.
			var wLife *Window
			lifePanic := false
			wLife, err = a.OpenWindow(WindowOptions{
				Title: "WLife",
				OnActiveChange: func(_ *Cx, active bool) {
					if !active && lifePanic {
						lifePanic = false
						wLife.Hide()
						panic("lifecycle_active_change_hide_boom")
					}
				},
			}, Div())
			if err != nil {
				t.Fatalf("open WLife: %v", err)
			}
			fws["WLife"].h.FocusChanged(true)
			fws["WLife"].hideCnt = 0
			lifePanic = true
			var pvLife any
			func() {
				defer func() { pvLife = recover() }()
				fws["WLife"].h.FocusChanged(false)
			}()
			if pvLife != "lifecycle_active_change_hide_boom" {
				t.Fatalf("FocusChanged(false) panic = %v, want lifecycle_active_change_hide_boom", pvLife)
			}
			if wLife.Visible() || fws["WLife"].hideCnt != 0 || !a.modal.safepointSched() {
				t.Fatalf("WLife unwind must defer native Hide to safepoint: vis=%v hideCnt=%d sched=%v",
					wLife.Visible(), fws["WLife"].hideCnt, a.modal.safepointSched())
			}
			plat.drainPosts()
			if wLife.Visible() || fws["WLife"].hideCnt != 1 || !wLife.ime.nativeHidden || wLife.ime.pendingActivate {
				t.Fatalf("WLife safepoint did not flush native Hide: vis=%v hideCnt=%d nativeHidden=%v pendAct=%v",
					wLife.Visible(), fws["WLife"].hideCnt, wLife.ime.nativeHidden, wLife.ime.pendingActivate)
			}

			// (c) Restored subtree reversal inside flushNativeLifecycle: outer show reveals PSub,
			// subtree restore CSub postEvent calls PSub.Hide() then panics -> zero native Hide on
			// unwind; when native mirror is visible, safepoint flushes native Hide x1.
			pSub, err := a.OpenWindow(WindowOptions{Title: "PSub"}, Div())
			if err != nil {
				t.Fatalf("open PSub: %v", err)
			}
			cSub, err := a.OpenWindow(WindowOptions{Title: "CSub", Parent: pSub}, Div())
			if err != nil {
				t.Fatalf("open CSub: %v", err)
			}
			pSub.Hide()
			pSub.ime.nativeHidden = false
			fws["PSub"].hideCnt = 0
			cSub.pipeline.enqueuePostEvent(func() {
				pSub.Hide()
				panic("subtree_restore_reverses_parent_hide_boom")
			})
			var pvSub any
			func() {
				defer func() { pvSub = recover() }()
				pSub.show()
			}()
			if pvSub != "subtree_restore_reverses_parent_hide_boom" {
				t.Fatalf("PSub.show subtree panic = %v, want subtree_restore_reverses_parent_hide_boom", pvSub)
			}
			if pSub.Visible() || fws["PSub"].hideCnt != 0 || !a.modal.safepointSched() {
				t.Fatalf("PSub unwind must defer native Hide to safepoint: vis=%v hideCnt=%d sched=%v",
					pSub.Visible(), fws["PSub"].hideCnt, a.modal.safepointSched())
			}
			plat.drainPosts()
			if pSub.Visible() || fws["PSub"].hideCnt != 1 || !pSub.ime.nativeHidden {
				t.Fatalf("PSub safepoint did not flush native Hide: vis=%v hideCnt=%d nativeHidden=%v",
					pSub.Visible(), fws["PSub"].hideCnt, pSub.ime.nativeHidden)
			}

			// (d) Zero-callback unwind + secondary safepoint panic recovery: PBound.Hide() unwind
			// runs zero secondary callbacks; first safepoint triggers CBound's postEvent which calls
			// PBound.Hide() and panics; rescheduled second safepoint flushes native Hide x1 for PBound.
			pBound, err := a.OpenWindow(WindowOptions{Title: "PBound"}, Div())
			if err != nil {
				t.Fatalf("open PBound: %v", err)
			}
			cBoundOv := NewState(true)
			cBoundPanicked := false
			secondaryRuns := 0
			var cBound *Window
			cBound, err = a.OpenWindow(WindowOptions{Title: "CBound", Parent: pBound}, Func(func(cx *Cx) Element {
				var ov Element
				if cBoundOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							cBoundOv.Set(false)
							if !cBoundPanicked {
								cBoundPanicked = true
								pBound.Activate()
								cBound.pipeline.enqueuePostEvent(func() {
									secondaryRuns++
									a.modal.setSyncDirty()
									pBound.Hide()
									panic("secondary_safepoint_boom")
								})
								panic("primary_hide_reversal_boom")
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open CBound: %v", err)
			}
			fws["CBound"].h.Frame(platform.FrameInfo{})
			fws["CBound"].h.FocusChanged(true)
			fws["PBound"].hideCnt = 0
			var pvBound any
			func() {
				defer func() { pvBound = recover() }()
				pBound.Hide()
			}()
			if pvBound != "primary_hide_reversal_boom" {
				t.Fatalf("primary hide reversal panic = %v, want primary_hide_reversal_boom", pvBound)
			}
			if secondaryRuns != 0 || pBound.ime.convergeDepth != 0 || pBound.ime.pendingActivate || !a.modal.safepointSched() {
				t.Fatalf("unwind must run 0 secondary callbacks and schedule safepoint: secondaryRuns=%d depth=%d pendAct=%v sched=%v",
					secondaryRuns, pBound.ime.convergeDepth, pBound.ime.pendingActivate, a.modal.safepointSched())
			}
			var pvSec any
			func() {
				defer func() { pvSec = recover() }()
				plat.drainPosts()
			}()
			if pvSec != "secondary_safepoint_boom" {
				t.Fatalf("first safepoint panic = %v, want secondary_safepoint_boom", pvSec)
			}
			if secondaryRuns != 1 || pBound.Visible() || !a.modal.safepointSched() || a.modal.safepointConsecPanics != 1 {
				t.Fatalf("post-secondary safepoint state = (runs=%d pVis=%v sched=%v consec=%d), want 1/false/true/1",
					secondaryRuns, pBound.Visible(), a.modal.safepointSched(), a.modal.safepointConsecPanics)
			}
			plat.drainPosts()
			if pBound.Visible() || cBound.Visible() || fws["PBound"].hideCnt != 1 || !pBound.ime.nativeHidden || a.modal.safepointConsecPanics != 0 {
				t.Fatalf("rescheduled safepoint did not finish PBound native Hide: pVis=%v cVis=%v hideCnt=%d nativeHidden=%v consec=%d",
					pBound.Visible(), cBound.Visible(), fws["PBound"].hideCnt, pBound.ime.nativeHidden, a.modal.safepointConsecPanics)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("restore_modal_focus_skips_parent_with_closing_ancestor", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// Grandparent G has sibling branches P->C and S->SC. Closing S holds
			// winModalClosingTree while SC.OnClosed closes C; C's post-close plan
			// captures restoreParent = P, then C.OnClosed marks ancestor G deferred-closing
			// (while S's active closing tree blocks immediate drain so P stays open and
			// non-closing). restoreModalFocusAfterClose(P) must hit the ancestor guard
			// P.isSelfOrAncestorClosingForModal() and skip activating P.
			g, err := a.OpenWindow(WindowOptions{Title: "G"}, Div())
			if err != nil {
				t.Fatalf("open G: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{Title: "P", Parent: g}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var sawAncestorOnly bool
			c, err := a.OpenWindow(WindowOptions{
				Title:  "C",
				Parent: p,
				Kind:   WindowKindDialog,
				Modal:  WindowModalityWindow,
				OnClosed: func() {
					g.meta.modalFlags |= winModalDeferredClose
					sawAncestorOnly = !p.closed && !p.isClosingForModal() && p.isSelfOrAncestorClosingForModal()
				},
			}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			s, err := a.OpenWindow(WindowOptions{Title: "S", Parent: g}, Div())
			if err != nil {
				t.Fatalf("open S: %v", err)
			}
			_, err = a.OpenWindow(WindowOptions{
				Title:  "SC",
				Parent: s,
				OnClosed: func() {
					c.Close()
				},
			}, Div())
			if err != nil {
				t.Fatalf("open SC: %v", err)
			}
			fws["P"].activateCnt = 0
			s.Close()
			if !sawAncestorOnly {
				t.Fatal("precondition: expected P to be non-closing with deferred-closing ancestor G during C.OnClosed")
			}
			if fws["P"].activateCnt != 0 {
				t.Fatalf("intermediate parent P under deferred-closing grandparent G unexpectedly received focus: activateCnt=%d",
					fws["P"].activateCnt)
			}
			plat.drainPosts()
			if !g.closed || !p.closed || !c.closed || !s.closed || len(a.windows) != 0 {
				t.Fatalf("deferred grandparent cascade did not finish: g=%v p=%v c=%v s=%v wins=%d",
					g.closed, p.closed, c.closed, s.closed, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("utility_close_panic_resumes_remaining_utility_and_cancels_on_new_primary", func(t *testing.T) {
		// (a) Real window: P closes cleanly, then U1.OnClosed panics mid-closeRemainingUtilityWindows;
		// utilityClose must transition back to utilityClosePending and schedule a safepoint that
		// closes remaining utility U2 and returns to utilityCloseIdle.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		app1 := NewApp()
		err := app1.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			u1, err := a.OpenWindow(WindowOptions{
				Title:    "U1",
				Kind:     WindowKindUtility,
				OnClosed: func() { panic("u1_on_closed_boom") },
			}, Div())
			if err != nil {
				t.Fatalf("open U1: %v", err)
			}
			u2, err := a.OpenWindow(WindowOptions{Title: "U2", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open U2: %v", err)
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Close()
			}()
			if pv != "u1_on_closed_boom" {
				t.Fatalf("P.Close utility panic = %v, want u1_on_closed_boom", pv)
			}
			if !p.closed || !u1.closed || u2.closed || a.modal.utilityClose != utilityClosePending || !a.modal.safepointSched() {
				t.Fatalf("U1 panic must keep utilityClosePending and schedule safepoint for U2: p=%v u1=%v u2=%v phase=%v sched=%v",
					p.closed, u1.closed, u2.closed, a.modal.utilityClose, a.modal.safepointSched())
			}
			plat.drainPosts()
			if !u2.closed || a.modal.utilityClose != utilityCloseIdle || len(a.windows) != 0 {
				t.Fatalf("safepoint did not close remaining utility U2: u2=%v phase=%v wins=%d",
					u2.closed, a.modal.utilityClose, len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(resume U2): %v", err)
		}

		// (b) Headless: P closes -> U1 panics in OnUnmount -> before safepoint runs, a new
		// primary window P2 opens -> safepoint sees hasPrimaryWindow() and cancels utilityClose
		// back to utilityCloseIdle without closing U2.
		appH := NewApp()
		defer appH.closeApp()
		appH.quitOnLast = true
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "P1",
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		u1H := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "U1H", Kind: uint8(WindowKindUtility),
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Mount(func(*InitContext) *orderUnmountComp {
				return &orderUnmountComp{onUnmount: func() { panic("u1h_unmount_boom") }}
			}),
		})
		u2H := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "U2H", Kind: uint8(WindowKindUtility),
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		var p2H *headlessCore
		t.Cleanup(func() {
			for _, hc := range []*headlessCore{pH, u1H, u2H, p2H} {
				if hc != nil && hc.win != nil && hc.win.pipeline != nil && hc.win.pipeline.lastVerifyErr != nil {
					t.Errorf("headless %q recorded sticky incremental verify error: %v", hc.win.Title(), hc.win.pipeline.lastVerifyErr)
				}
			}
		})

		var pvH any
		func() {
			defer func() { pvH = recover() }()
			pH.Close()
		}()
		if pvH != "u1h_unmount_boom" {
			t.Fatalf("headless U1 unmount panic = %v, want u1h_unmount_boom", pvH)
		}
		if !pH.closed || !u1H.closed || u2H.closed || appH.modal.utilityClose != utilityClosePending || !appH.modal.safepointSched() {
			t.Fatalf("headless U1 panic state = (p=%v u1=%v u2=%v phase=%v sched=%v)",
				pH.closed, u1H.closed, u2H.closed, appH.modal.utilityClose, appH.modal.safepointSched())
		}
		p2H = newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "P2",
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div(),
		})
		p2H.Frame()
		if err := p2H.VerifyIncremental(); err != nil {
			t.Fatalf("p2H VerifyIncremental: %v", err)
		}
		if appH.modal.utilityClose != utilityCloseIdle || u2H.closed || p2H.closed {
			t.Fatalf("new primary P2 must cancel utilityClose and preserve U2: phase=%v u2Closed=%v p2Closed=%v",
				appH.modal.utilityClose, u2H.closed, p2H.closed)
		}
		u2H.Frame()
		if err := u2H.VerifyIncremental(); err != nil {
			t.Fatalf("u2H VerifyIncremental: %v", err)
		}
	})

	t.Run("hidden_modal_activate_panic_heals_via_safepoint_without_unwind_outbound", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Kind: WindowKindDialog, Modal: WindowModalityApplication, Hidden: true,
			}, Div())
			if err != nil {
				t.Fatalf("open hidden modal M: %v", err)
			}
			fws["M"].activateCnt = 0
			fws["M"].showNoActCnt = 0
			m.pipeline.enqueuePostEvent(func() {
				panic("hidden_modal_show_boom")
			})

			var pv any
			func() {
				defer func() { pv = recover() }()
				m.Activate()
			}()
			if pv != "hidden_modal_show_boom" {
				t.Fatalf("M.Activate panic = %v, want hidden_modal_show_boom", pv)
			}
			// Zero native calls on panic unwind; safepoint must be scheduled.
			if !m.Visible() || fws["M"].activateCnt != 0 || fws["M"].showNoActCnt != 0 || !m.ime.nativeHidden {
				t.Fatalf("unwind emitted unexpected native reveal: vis=%v act=%d showNoAct=%d nativeHidden=%v",
					m.Visible(), fws["M"].activateCnt, fws["M"].showNoActCnt, m.ime.nativeHidden)
			}
			if !a.modal.reconcileDirty() || !a.modal.syncDirty() || !a.modal.safepointSched() {
				t.Fatalf("expected safepoint scheduled after hidden modal panic: rec=%v sync=%v sched=%v",
					a.modal.reconcileDirty(), a.modal.syncDirty(), a.modal.safepointSched())
			}

			// Safepoint syncs modal blocking onto P and reveals M via ShowWithoutActivating.
			plat.drainPosts()
			if fws["M"].showNoActCnt != 1 || fws["M"].activateCnt != 0 || m.ime.nativeHidden || m.ime.nativeVisUnknown {
				t.Fatalf("safepoint did not reveal hidden modal M non-activating: showNoAct=%d act=%d nativeHidden=%v unknown=%v",
					fws["M"].showNoActCnt, fws["M"].activateCnt, m.ime.nativeHidden, m.ime.nativeVisUnknown)
			}
			if !p.isModalBlocked() || p.platModalBlockScope() != platform.ModalBlockAppExternal || a.modal.syncDirty() || a.modal.reconcileDirty() {
				t.Fatalf("safepoint did not sync modal block onto P: blocked=%v scope=%v sync=%v rec=%v",
					p.isModalBlocked(), p.platModalBlockScope(), a.modal.syncDirty(), a.modal.reconcileDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("platform_hide_panic_after_reentrant_activate_sets_unknown_and_safepoint_recovers", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Title: "W"}, Div())
			if err != nil {
				t.Fatalf("open W: %v", err)
			}
			fws["W"].activateCnt = 0
			fws["W"].showNoActCnt = 0
			fws["W"].hideCnt = 0
			// Simulate Win32 Hide() whose internal callback re-enters w.Activate() and then
			// completes SW_HIDE before rethrowing: dispatchNativeHide must mark nativeVisUnknown
			// without rolling nativeHidden back to false, so safepoint forces a reveal.
			fws["W"].onHide = func(_ *fakeModalScopeWindow) {
				fws["W"].onHide = nil
				w.Activate()
				panic("win32_hide_reentrant_activate_boom")
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				w.Hide()
			}()
			if pv != "win32_hide_reentrant_activate_boom" {
				t.Fatalf("W.Hide platform panic = %v, want win32_hide_reentrant_activate_boom", pv)
			}
			if !w.Visible() || !w.ime.nativeVisUnknown || !w.ime.nativeHidden || !a.modal.safepointSched() {
				t.Fatalf("post-panic unknown mirror state = (vis=%v unknown=%v nativeHidden=%v sched=%v), want true/true/true/true",
					w.Visible(), w.ime.nativeVisUnknown, w.ime.nativeHidden, a.modal.safepointSched())
			}
			plat.drainPosts()
			if !w.Visible() || w.ime.nativeVisUnknown || w.ime.nativeHidden || fws["W"].showNoActCnt != 1 {
				t.Fatalf("safepoint did not clear nativeVisUnknown via reveal: vis=%v unknown=%v nativeHidden=%v showNoAct=%d",
					w.Visible(), w.ime.nativeVisUnknown, w.ime.nativeHidden, fws["W"].showNoActCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("persistent_safepoint_panic_circuit_breaker_and_reset_on_window_action", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			other, err := a.OpenWindow(WindowOptions{Title: "Other"}, Div())
			if err != nil {
				t.Fatalf("open Other: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			boomEnabled := true
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if boomEnabled && scope == platform.ModalBlockNone {
					panic("persistent_modal_scope_boom")
				}
			}

			// Initial Hide panics in syncModalState and schedules safepoint.
			var pvInit any
			func() {
				defer func() { pvInit = recover() }()
				m.Hide()
			}()
			if pvInit != "persistent_modal_scope_boom" {
				t.Fatalf("initial M.Hide panic = %v, want persistent_modal_scope_boom", pvInit)
			}
			// Drain up to maxModalSafepointPanicRetries consecutive panicking ticks; the
			// circuit breaker must pause rescheduling and record errModalSafepointPanicLimit.
			for tick := range maxModalSafepointPanicRetries {
				if !a.modal.safepointSched() {
					t.Fatalf("tick %d: expected safepoint scheduled before reaching retry limit", tick)
				}
				var pv any
				func() {
					defer func() { pv = recover() }()
					plat.drainPosts()
				}()
				if pv != "persistent_modal_scope_boom" {
					t.Fatalf("tick %d safepoint panic = %v, want persistent_modal_scope_boom", tick, pv)
				}
			}
			if a.modal.safepointConsecPanics != maxModalSafepointPanicRetries || a.modal.safepointSched() {
				t.Fatalf("circuit breaker did not pause safepoint: consec=%d sched=%v",
					a.modal.safepointConsecPanics, a.modal.safepointSched())
			}
			foundLimitErr := false
			for _, e := range a.errLedger.entries {
				if errors.Is(e, errModalSafepointPanicLimit) {
					foundLimitErr = true
					break
				}
			}
			if !foundLimitErr {
				t.Fatalf("expected errModalSafepointPanicLimit in errLedger, got %v", a.errLedger.entries)
			}

			// Clearing the fault and invoking an explicit window action resets the budget and
			// reschedules safepoint to finish unblocking P and hiding M natively.
			boomEnabled = false
			other.Activate()
			if a.modal.safepointConsecPanics != 0 || !a.modal.safepointSched() {
				t.Fatalf("explicit window action did not reset panic budget and reschedule: consec=%d sched=%v",
					a.modal.safepointConsecPanics, a.modal.safepointSched())
			}
			plat.drainPosts()
			if a.modal.syncDirty() || a.modal.reconcileDirty() || p.isModalBlocked() || !m.ime.nativeHidden {
				t.Fatalf("recovered safepoint did not finish reconciling P/M: sync=%v rec=%v pBlocked=%v mNativeHidden=%v",
					a.modal.syncDirty(), a.modal.reconcileDirty(), p.isModalBlocked(), m.ime.nativeHidden)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("utility_close_pending_canceled_by_set_quit_on_last_false_and_safepoint_u1_panic_resumes_u2", func(t *testing.T) {
		// (a) SetQuitOnLastWindowClosed(false) cancels utilityClosePending immediately and
		// direct quitOnLast=false cancellation inside safepoint also settles without livelock.
		for _, viaSetter := range []bool{true, false} {
			name := "direct_flag_false"
			if viaSetter {
				name = "via_setter"
			}
			t.Run(name, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					return &fakeModalScopeWindow{
						fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
						name:           opts.Title,
					}, nil
				}
				app := NewApp()
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					a.quitOnLast = true
					p, err := a.OpenWindow(WindowOptions{
						Title:    "P",
						OnClosed: func() { panic("primary_close_cancel_boom") },
					}, Div())
					if err != nil {
						t.Fatalf("open P: %v", err)
					}
					u, err := a.OpenWindow(WindowOptions{Title: "U", Kind: WindowKindUtility}, Div())
					if err != nil {
						t.Fatalf("open U: %v", err)
					}
					var pv any
					func() {
						defer func() { pv = recover() }()
						p.Close()
					}()
					if pv != "primary_close_cancel_boom" {
						t.Fatalf("P.Close panic = %v, want primary_close_cancel_boom", pv)
					}
					if a.modal.utilityClose != utilityClosePending || !a.modal.safepointSched() {
						t.Fatalf("precondition failed: utilityClose=%v sched=%v", a.modal.utilityClose, a.modal.safepointSched())
					}
					if viaSetter {
						a.SetQuitOnLastWindowClosed(false)
						if a.modal.utilityClose != utilityCloseIdle {
							t.Fatalf("SetQuitOnLastWindowClosed(false) did not reset utilityCloseIdle, got %v", a.modal.utilityClose)
						}
					} else {
						a.quitOnLast = false
					}
					plat.drainPosts()
					if a.modal.utilityClose != utilityCloseIdle || a.modal.safepointSched() || u.closed {
						t.Fatalf("cancel post-drain state = (utilityClose=%v sched=%v uClosed=%v), want idle/false/false",
							a.modal.utilityClose, a.modal.safepointSched(), u.closed)
					}
					a.Quit()
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform(%s): %v", name, err)
				}
			})
		}

		// (b) Standalone safepoint-driven U1 panic resumes U2 on the next safepoint tick:
		// first P.OnClosed panics (leaving utilityClosePending after finishClosed exits),
		// then independent safepoint #1 runs closeRemainingUtilityWindows and U1.OnClosed
		// panics, keeping utilityClosePending so safepoint #2 closes U2 cleanly.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			return &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.quitOnLast = true
			p, err := a.OpenWindow(WindowOptions{
				Title:    "P",
				OnClosed: func() { panic("primary_on_closed_boom") },
			}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			u1, err := a.OpenWindow(WindowOptions{
				Title:    "U1",
				Kind:     WindowKindUtility,
				OnClosed: func() { panic("safepoint_u1_on_closed_boom") },
			}, Div())
			if err != nil {
				t.Fatalf("open U1: %v", err)
			}
			u2, err := a.OpenWindow(WindowOptions{Title: "U2", Kind: WindowKindUtility}, Div())
			if err != nil {
				t.Fatalf("open U2: %v", err)
			}
			var pvP any
			func() {
				defer func() { pvP = recover() }()
				p.Close()
			}()
			if pvP != "primary_on_closed_boom" {
				t.Fatalf("P.Close panic = %v, want primary_on_closed_boom", pvP)
			}
			if !p.closed || u1.closed || u2.closed || a.modal.utilityClose != utilityClosePending || !a.modal.safepointSched() {
				t.Fatalf("post P.Close state = (p=%v u1=%v u2=%v phase=%v sched=%v)",
					p.closed, u1.closed, u2.closed, a.modal.utilityClose, a.modal.safepointSched())
			}
			var pvU1 any
			func() {
				defer func() { pvU1 = recover() }()
				plat.drainPosts()
			}()
			if pvU1 != "safepoint_u1_on_closed_boom" {
				t.Fatalf("safepoint #1 U1 panic = %v, want safepoint_u1_on_closed_boom", pvU1)
			}
			if !u1.closed || u2.closed || a.modal.utilityClose != utilityClosePending || !a.modal.safepointSched() {
				t.Fatalf("post safepoint #1 state = (u1=%v u2=%v phase=%v sched=%v)",
					u1.closed, u2.closed, a.modal.utilityClose, a.modal.safepointSched())
			}
			plat.drainPosts()
			if !u2.closed || a.modal.utilityClose != utilityCloseIdle || a.modal.safepointSched() || len(a.windows) != 0 {
				t.Fatalf("safepoint #2 did not finish closing U2: u2=%v phase=%v sched=%v wins=%d",
					u2.closed, a.modal.utilityClose, a.modal.safepointSched(), len(a.windows))
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(safepoint U1->U2): %v", err)
		}
	})
}

func TestModalOutboundBarrierCascadeAndSafepointBounds(t *testing.T) {
	t.Run("parent_visible_child_restore_show_and_sync_panics_heal_via_safepoint", func(t *testing.T) {
		// (a) Parent P is already natively visible (nativeHidden == false); P.show() restores
		// hiddenByParent children C1/C2, and C1.ShowWithoutActivating panics inside
		// flushNativeLifecycle. Unwind must issue zero further native calls and schedule
		// safepoint which reveals both C1 and C2 cleanly.
		plat1 := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws1 := map[string]*fakeModalScopeWindow{}
		plat1.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat1, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws1[opts.Title] = fw
			return fw, nil
		}
		app1 := NewApp()
		err := app1.runWithPlatform(plat1, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			p.Hide()
			// Simulate P already natively visible so P itself has needsNativeVisibilitySync()==false
			// when flushNativeLifecycle unwinds after C1's ShowWithoutActivating panics.
			p.ime.nativeHidden = false
			fws1["C1"].showNoActCnt = 0
			fws1["C2"].showNoActCnt = 0
			fws1["C1"].onShowNoActivate = func(_ *fakeModalScopeWindow) {
				panic("child_show_no_act_boom")
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.show()
			}()
			if pv != "child_show_no_act_boom" {
				t.Fatalf("P.show child reveal panic = %v, want child_show_no_act_boom", pv)
			}
			if fws1["C2"].showNoActCnt != 0 || !c1.ime.nativeVisUnknown || !a.modal.reconcileDirty() || !a.modal.syncDirty() || !a.modal.safepointSched() {
				t.Fatalf("post-panic state = (c2Show=%d c1Unknown=%v rec=%v sync=%v sched=%v), want 0/true/true/true/true",
					fws1["C2"].showNoActCnt, c1.ime.nativeVisUnknown, a.modal.reconcileDirty(), a.modal.syncDirty(), a.modal.safepointSched())
			}
			fws1["C1"].onShowNoActivate = nil
			plat1.drainPosts()
			if !c1.Visible() || !c2.Visible() || c1.ime.nativeHidden || c1.ime.nativeVisUnknown || c2.ime.nativeHidden || c2.ime.nativeVisUnknown || fws1["C2"].showNoActCnt != 1 {
				t.Fatalf("safepoint did not reveal C1/C2 cleanly: C1(vis=%v,nh=%v,unk=%v) C2(vis=%v,nh=%v,unk=%v,show=%d)",
					c1.Visible(), c1.ime.nativeHidden, c1.ime.nativeVisUnknown, c2.Visible(), c2.ime.nativeHidden, c2.ime.nativeVisUnknown, fws1["C2"].showNoActCnt)
			}
			if a.modal.reconcileDirty() || a.modal.syncDirty() {
				t.Fatalf("safepoint left dirty modal flags: rec=%v sync=%v", a.modal.reconcileDirty(), a.modal.syncDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(child show panic): %v", err)
		}

		// (b) Parent P (already natively visible) undergoes Hide()->Activate() reversal inside
		// child C1's OnDismiss, then syncModalState panics inside flushNativeLifecycle before
		// presenting restored C1. Unwind must set reconcileDirty+syncDirty, emit zero native
		// calls, and safepoint must reveal C1 and clean all flags.
		plat2 := newFakeRealPlatform()
		fws2 := map[string]*fakeModalScopeWindow{}
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws2[opts.Title] = fw
			return fw, nil
		}
		app2 := NewApp()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var p *Window
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c1OvOpen := NewState(true)
			reversed := false
			c1, err := a.OpenWindow(WindowOptions{
				Title: "C1", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Func(func(cx *Cx) Element {
				var ov Element
				if c1OvOpen.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							c1OvOpen.Set(false)
							if !reversed {
								reversed = true
								p.Activate()
							}
						},
						Content: func(*Cx) Element {
							return Div().Style(NewStyle().Width(60).Height(30).Build())
						},
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			fws2["C1"].h.Frame(platform.FrameInfo{})
			fws2["C1"].h.FocusChanged(true)
			fws2["P"].activateCnt = 0
			fws2["C1"].showNoActCnt = 0
			armSyncPanic := false
			fws2["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if scope == platform.ModalBlockNone {
					// After C1 hides and unblocks P, arm panic for the re-block sync on C1 restore.
					armSyncPanic = true
					return
				}
				if armSyncPanic && scope != platform.ModalBlockNone {
					armSyncPanic = false
					panic("flush_restore_sync_modal_boom")
				}
			}

			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Hide()
			}()
			if pv != "flush_restore_sync_modal_boom" {
				t.Fatalf("Hide->Activate sync panic = %v, want flush_restore_sync_modal_boom", pv)
			}
			if !p.Visible() || !c1.Visible() || fws2["C1"].showNoActCnt != 0 || fws2["P"].activateCnt != 0 {
				t.Fatalf("unwind emitted native calls: P(vis=%v,act=%d) C1(vis=%v,show=%d)",
					p.Visible(), fws2["P"].activateCnt, c1.Visible(), fws2["C1"].showNoActCnt)
			}
			if !a.modal.reconcileDirty() || !a.modal.syncDirty() || !a.modal.safepointSched() {
				t.Fatalf("flushNativeLifecycle panic did not mark safepoint dirty: rec=%v sync=%v sched=%v",
					a.modal.reconcileDirty(), a.modal.syncDirty(), a.modal.safepointSched())
			}
			fws2["P"].onSetScope = nil
			plat2.drainPosts()
			if !c1.Visible() || c1.ime.nativeHidden || c1.ime.nativeVisUnknown || fws2["C1"].showNoActCnt != 1 || !p.isModalBlocked() {
				t.Fatalf("safepoint did not reveal C1 and re-block P: C1(vis=%v,nh=%v,unk=%v,show=%d) pBlocked=%v",
					c1.Visible(), c1.ime.nativeHidden, c1.ime.nativeVisUnknown, fws2["C1"].showNoActCnt, p.isModalBlocked())
			}
			if a.modal.reconcileDirty() || a.modal.syncDirty() {
				t.Fatalf("safepoint left dirty flags: rec=%v sync=%v", a.modal.reconcileDirty(), a.modal.syncDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(Hide->Activate sync panic): %v", err)
		}
	})

	t.Run("focus_modal_blocker_blocked_target_panic_and_reentrant_hide", func(t *testing.T) {
		basePlat := newFakeRealPlatform()
		fdPlat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		var pendingCB func([]string, error)
		fdPlat.onOpenFilesCB = func(cb func([]string, error)) { pendingCB = cb }

		app := NewApp()
		err := app.runWithPlatform(fdPlat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m1, err := a.OpenWindow(WindowOptions{
				Title: "M1", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M1: %v", err)
			}
			// Attach an active file panel to M1 so M1 itself is modal-blocked while remaining
			// P's topmost blocker, exercising focusModalBlocker's target.isModalBlocked() branch.
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: m1}, func([]FileHandle, error) {})
			if pendingCB == nil || !m1.isModalBlocked() {
				t.Fatalf("precondition failed: pendingCB=%v m1Blocked=%v", pendingCB != nil, m1.isModalBlocked())
			}

			// (a) Panic inside target.dispatchNativeActivate(): sets nativeVisUnknown and schedules safepoint.
			fws["M1"].showNoActCnt = 0
			fws["M1"].onActivate = func(_ *fakeModalScopeWindow) {
				panic("blocker_activate_boom")
			}
			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Activate()
			}()
			if pv != "blocker_activate_boom" {
				t.Fatalf("focusModalBlocker panic = %v, want blocker_activate_boom", pv)
			}
			if !m1.ime.nativeVisUnknown || !a.modal.reconcileDirty() || !a.modal.syncDirty() || !a.modal.safepointSched() {
				t.Fatalf("focusModalBlocker panic post-state = (unk=%v rec=%v sync=%v sched=%v), want all true",
					m1.ime.nativeVisUnknown, a.modal.reconcileDirty(), a.modal.syncDirty(), a.modal.safepointSched())
			}
			fws["M1"].onActivate = nil
			basePlat.drainPosts()
			if m1.ime.nativeVisUnknown || m1.ime.nativeHidden || fws["M1"].showNoActCnt != 1 {
				t.Fatalf("safepoint did not heal M1 after blocker Activate panic: unk=%v nh=%v showNoAct=%d",
					m1.ime.nativeVisUnknown, m1.ime.nativeHidden, fws["M1"].showNoActCnt)
			}

			// (b) Re-entrant M1.Hide() inside target.dispatchNativeActivate(): held behind
			// convergeDepth barrier during Activate, then flushed cleanly once Activate returns.
			fws["M1"].hideCnt = 0
			hideCntInside := -1
			depthInside := 0
			fws["M1"].onActivate = func(_ *fakeModalScopeWindow) {
				fws["M1"].onActivate = nil
				depthInside = m1.ime.convergeDepth
				m1.Hide()
				hideCntInside = fws["M1"].hideCnt
			}
			p.Activate()
			if depthInside == 0 || hideCntInside != 0 {
				t.Fatalf("re-entrant Hide during focusModalBlocker Activate interleaved: depth=%d hideInside=%d",
					depthInside, hideCntInside)
			}
			if m1.Visible() || fws["M1"].hideCnt != 1 || !m1.ime.nativeHidden || m1.ime.nativeVisUnknown {
				t.Fatalf("post-Activate deferred Hide did not flush cleanly: vis=%v hideCnt=%d nh=%v unk=%v",
					m1.Visible(), fws["M1"].hideCnt, m1.ime.nativeHidden, m1.ime.nativeVisUnknown)
			}
			pendingCB(nil, ErrCanceled)
			basePlat.drainPosts()
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("restored_child_show_without_activating_reentrant_hide_defers_until_return", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			p.Hide()
			fws["P"].activateCnt = 0
			fws["C"].hideCnt = 0
			hideInside := -1
			depthInside := 0
			fws["C"].onShowNoActivate = func(_ *fakeModalScopeWindow) {
				fws["C"].onShowNoActivate = nil
				depthInside = c.ime.convergeDepth
				c.Hide()
				hideInside = fws["C"].hideCnt
			}
			p.Activate()
			if depthInside == 0 || hideInside != 0 {
				t.Fatalf("re-entrant child Hide interleaved during ShowWithoutActivating: depth=%d hideInside=%d",
					depthInside, hideInside)
			}
			if c.Visible() || fws["C"].hideCnt != 1 || !c.ime.nativeHidden || c.ime.nativeVisUnknown {
				t.Fatalf("deferred child Hide did not settle after ShowWithoutActivating returned: vis=%v hideCnt=%d nh=%v unk=%v",
					c.Visible(), fws["C"].hideCnt, c.ime.nativeHidden, c.ime.nativeVisUnknown)
			}
			if !p.Visible() || fws["P"].activateCnt != 1 {
				t.Fatalf("parent P did not finish Activate: vis=%v act=%d", p.Visible(), fws["P"].activateCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("safepoint_exhausts_reconcile_steps_and_defers_reentrant_callbacks", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// (a) Re-entrant Activate inside safepoint Hide and re-entrant Hide inside safepoint
			// ShowWithoutActivating are both guarded by convergeDepth > 0 and honored on the next pass.
			w1, err := a.OpenWindow(WindowOptions{Title: "W1"}, Div())
			if err != nil {
				t.Fatalf("open W1: %v", err)
			}
			w2, err := a.OpenWindow(WindowOptions{Title: "W2"}, Div())
			if err != nil {
				t.Fatalf("open W2: %v", err)
			}
			w1.Hide()
			w1.ime.nativeHidden = false
			fws["W1"].activateCnt = 0
			fws["W1"].hideCnt = 0
			w1DepthInside := 0
			w1ActInside := -1
			fws["W1"].onHide = func(_ *fakeModalScopeWindow) {
				fws["W1"].onHide = nil
				w1DepthInside = w1.ime.convergeDepth
				w1.Activate()
				w1ActInside = fws["W1"].activateCnt
			}

			w2.ime.nativeHidden = true
			fws["W2"].showNoActCnt = 0
			fws["W2"].hideCnt = 0
			w2DepthInside := 0
			w2HideInside := -1
			fws["W2"].onShowNoActivate = func(_ *fakeModalScopeWindow) {
				fws["W2"].onShowNoActivate = nil
				w2DepthInside = w2.ime.convergeDepth
				w2.Hide()
				w2HideInside = fws["W2"].hideCnt
			}

			a.modal.setReconcileDirty()
			a.scheduleModalSyncSafepoint()
			plat.drainPosts()
			if w1DepthInside == 0 || w1ActInside != 0 || !w1.Visible() || fws["W1"].activateCnt != 1 || w1.ime.pendingActivate {
				t.Fatalf("safepoint W1 re-entrant Activate mismatch: depth=%d actInside=%d vis=%v act=%d pendAct=%v",
					w1DepthInside, w1ActInside, w1.Visible(), fws["W1"].activateCnt, w1.ime.pendingActivate)
			}
			if w2DepthInside == 0 || w2HideInside != 0 || w2.Visible() || fws["W2"].hideCnt != 1 || !w2.ime.nativeHidden {
				t.Fatalf("safepoint W2 re-entrant Hide mismatch: depth=%d hideInside=%d vis=%v hide=%d nh=%v",
					w2DepthInside, w2HideInside, w2.Visible(), fws["W2"].hideCnt, w2.ime.nativeHidden)
			}

			// (b) Exhausting maxIMELifecycleConvergeItr (16) iterations in reconcileWindowsAtSafepoint
			// marks reconcileDirty+syncDirty and reschedules a continuation safepoint without
			// incrementing safepointConsecPanics.
			wLoop, err := a.OpenWindow(WindowOptions{Title: "WLoop"}, Div())
			if err != nil {
				t.Fatalf("open WLoop: %v", err)
			}
			wLoop.Hide()
			wLoop.ime.nativeHidden = false
			fws["WLoop"].hideCnt = 0
			fws["WLoop"].showNoActCnt = 0
			flipsRemaining := maxIMELifecycleConvergeItr
			fws["WLoop"].onHide = func(_ *fakeModalScopeWindow) {
				if flipsRemaining > 0 {
					flipsRemaining--
					wLoop.show()
				}
			}
			fws["WLoop"].onShowNoActivate = func(_ *fakeModalScopeWindow) {
				if flipsRemaining > 0 {
					flipsRemaining--
					wLoop.Hide()
				}
			}
			drainPasses := 0
			var turn1Ops int
			var turn1ReconcileDirty, turn1Scheduled bool
			h := a.host.Load()
			h.testAfterDrainPass = func() {
				drainPasses++
				if drainPasses == 1 {
					turn1Ops = fws["WLoop"].hideCnt + fws["WLoop"].showNoActCnt
					turn1ReconcileDirty = a.modal.reconcileDirty()
					turn1Scheduled = a.modal.safepointSched()
				}
			}
			defer func() { h.testAfterDrainPass = nil }()
			a.modal.setReconcileDirty()
			a.scheduleModalSyncSafepoint()
			// Drain posted safepoint turns: 16 flips exhaust turn 1 (scheduling continuation),
			// and turn 2 performs the 17th native Hide to converge cleanly.
			plat.drainPosts()
			totalOps := fws["WLoop"].hideCnt + fws["WLoop"].showNoActCnt
			if turn1Ops != maxIMELifecycleConvergeItr || !turn1ReconcileDirty || !turn1Scheduled {
				t.Fatalf("turn 1 did not exhaust %d steps and schedule continuation: ops=%d rec=%v sched=%v",
					maxIMELifecycleConvergeItr, turn1Ops, turn1ReconcileDirty, turn1Scheduled)
			}
			if drainPasses < 2 || totalOps != maxIMELifecycleConvergeItr+1 || wLoop.Visible() || !wLoop.ime.nativeHidden || flipsRemaining != 0 || a.modal.reconcileDirty() || a.modal.syncDirty() || a.modal.safepointConsecPanics != 0 {
				t.Fatalf("16-step safepoint continuation did not run >=2 passes and settle: passes=%d totalOps=%d vis=%v nh=%v flipsRem=%d rec=%v sync=%v consec=%d",
					drainPasses, totalOps, wLoop.Visible(), wLoop.ime.nativeHidden, flipsRemaining, a.modal.reconcileDirty(), a.modal.syncDirty(), a.modal.safepointConsecPanics)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("window_close_clears_pending_activate_on_deferred_parent_and_resets_circuit_breaker", func(t *testing.T) {
		// (a) Deferred parent P receives nested Activate then Close during child close:
		// Window.Close() clears pendingActivate so flushing P's lifecycle never activates P.
		plat1 := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws1 := map[string]*fakeModalScopeWindow{}
		plat1.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat1, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws1[opts.Title] = fw
			return fw, nil
		}
		app1 := NewApp()
		err := app1.runWithPlatform(plat1, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			checked := false
			fws1["P"].activateCnt = 0
			_, err = a.OpenWindow(WindowOptions{
				Title:  "GC",
				Parent: c,
				OnClosed: func() {
					checked = true
					p.ime.convergeDepth++
					p.Activate()
					p.Close()
					p.ime.convergeDepth--
					p.flushNativeLifecycle()
				},
			}, Div())
			if err != nil {
				t.Fatalf("open GC: %v", err)
			}
			c.Close()
			plat1.drainPosts()
			if !checked || fws1["P"].activateCnt != 0 || !p.closed || !c.closed {
				t.Fatalf("deferred parent Close leaked Activate: checked=%v pAct=%d pClosed=%v cClosed=%v",
					checked, fws1["P"].activateCnt, p.closed, c.closed)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(deferred close clears pendingActivate): %v", err)
		}

		// (b) Closing the faulting modal window resets the 4-panic circuit breaker budget
		// and restarts safepoint reconciliation cleanly.
		plat2 := newFakeRealPlatform()
		fws2 := map[string]*fakeModalScopeWindow{}
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws2[opts.Title] = fw
			return fw, nil
		}
		app2 := NewApp()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			boomEnabled := true
			fws2["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if boomEnabled && scope == platform.ModalBlockNone {
					panic("close_reset_breaker_boom")
				}
			}
			var pvInit any
			func() {
				defer func() { pvInit = recover() }()
				m.Hide()
			}()
			if pvInit != "close_reset_breaker_boom" {
				t.Fatalf("initial M.Hide panic = %v, want close_reset_breaker_boom", pvInit)
			}
			for tick := range maxModalSafepointPanicRetries {
				var pv any
				func() {
					defer func() { pv = recover() }()
					plat2.drainPosts()
				}()
				if pv != "close_reset_breaker_boom" {
					t.Fatalf("tick %d panic = %v, want close_reset_breaker_boom", tick, pv)
				}
			}
			if a.modal.safepointConsecPanics != maxModalSafepointPanicRetries || a.modal.safepointSched() {
				t.Fatalf("circuit breaker did not pause: consec=%d sched=%v",
					a.modal.safepointConsecPanics, a.modal.safepointSched())
			}
			boomEnabled = false
			m.Close()
			plat2.drainPosts()
			if a.modal.safepointConsecPanics != 0 || a.modal.syncDirty() || a.modal.reconcileDirty() || p.isModalBlocked() {
				t.Fatalf("Window.Close did not reset circuit breaker and heal P: consec=%d sync=%v rec=%v pBlocked=%v",
					a.modal.safepointConsecPanics, a.modal.syncDirty(), a.modal.reconcileDirty(), p.isModalBlocked())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(close resets breaker): %v", err)
		}
	})

	t.Run("hidden_parent_independent_activated_child_survives_unrelated_safepoint", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			other, err := a.OpenWindow(WindowOptions{Title: "Other"}, Div())
			if err != nil {
				t.Fatalf("open Other: %v", err)
			}

			// Hide P normally (clears winModalPendingParentHide on C), then explicitly activate C
			// so C is a legitimate independently visible child under hidden parent P.
			p.Hide()
			if c.meta.modalFlags&winModalPendingParentHide != 0 || c.Visible() {
				t.Fatalf("normal P.Hide must clear pendingParentHide and hide C: cFlags=%v cVis=%v",
					c.meta.modalFlags, c.Visible())
			}
			c.Activate()
			if p.Visible() || !c.Visible() || c.meta.modalFlags&winModalHiddenByParent != 0 {
				t.Fatalf("explicit C.Activate under hidden P failed: pVis=%v cVis=%v cFlags=%v",
					p.Visible(), c.Visible(), c.meta.modalFlags)
			}
			fws["C"].hideCnt = 0

			// Trigger an unrelated panic on Other to run reconcileWindowsAtSafepoint.
			other.Hide()
			other.pipeline.enqueuePostEvent(func() {
				panic("unrelated_other_show_boom")
			})
			var pv any
			func() {
				defer func() { pv = recover() }()
				other.Activate()
			}()
			if pv != "unrelated_other_show_boom" {
				t.Fatalf("Other.Activate panic = %v, want unrelated_other_show_boom", pv)
			}
			if !a.modal.reconcileDirty() || !a.modal.safepointSched() {
				t.Fatalf("expected safepoint scheduled after unrelated panic: rec=%v sched=%v",
					a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			plat.drainPosts()
			if !c.Visible() || c.ime.nativeHidden || fws["C"].hideCnt != 0 {
				t.Fatalf("unrelated safepoint wrongly hid independently visible child C: vis=%v nh=%v hideCnt=%d",
					c.Visible(), c.ime.nativeHidden, fws["C"].hideCnt)
			}
			if !other.Visible() || other.ime.nativeHidden || a.modal.reconcileDirty() || a.modal.syncDirty() {
				t.Fatalf("safepoint did not settle unrelated Other: vis=%v nh=%v rec=%v sync=%v",
					other.Visible(), other.ime.nativeHidden, a.modal.reconcileDirty(), a.modal.syncDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("single_flight_native_visibility_blocks_nested_reentrant_outbound", func(t *testing.T) {
		// (a) Three-level GP -> P -> C: GP.Hide() hides C first (post-order). While pw_C.Hide()
		// is in flight (C.ime.nativeVisInFlight == true), its callback calls P.Activate(), which
		// tries to reveal C via dispatchNativeShowWithoutActivating. Single-flight must prevent
		// nested ShowWithoutActivating inside pw_C.Hide(), preserve nativeHidden==true until
		// Hide returns, then flush C's reveal cleanly once pw_C.Hide() unwinds.
		plat1 := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws1 := map[string]*fakeModalScopeWindow{}
		plat1.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat1, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws1[opts.Title] = fw
			return fw, nil
		}
		app1 := NewApp()
		err := app1.runWithPlatform(plat1, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			gp, err := a.OpenWindow(WindowOptions{Title: "GP"}, Div())
			if err != nil {
				t.Fatalf("open GP: %v", err)
			}
			p, err := a.OpenWindow(WindowOptions{Title: "P", Parent: gp}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			fws1["C"].showNoActCnt = 0
			fws1["C"].hideCnt = 0
			showInsideHide := -1
			nativeHiddenInside := false
			inFlightInside := false
			fws1["C"].onHide = func(_ *fakeModalScopeWindow) {
				fws1["C"].onHide = nil
				inFlightInside = c.ime.nativeVisInFlight
				// Activate GP so GP->P->C subtree restore runs while C's pw.Hide() is still in flight.
				gp.Activate()
				p.Activate()
				showInsideHide = fws1["C"].showNoActCnt
				nativeHiddenInside = c.ime.nativeHidden
			}

			gp.Hide()
			if !inFlightInside || showInsideHide != 0 || !nativeHiddenInside {
				t.Fatalf("single-flight failed during GP->P->C pw_C.Hide(): inFlight=%v showInside=%d nativeHiddenInside=%v",
					inFlightInside, showInsideHide, nativeHiddenInside)
			}
			if !c.Visible() || c.ime.nativeHidden || c.ime.nativeVisUnknown || c.ime.nativeVisInFlight || fws1["C"].showNoActCnt != 1 {
				t.Fatalf("deferred post-Hide reveal on C did not settle: vis=%v nh=%v unk=%v inFlight=%v showNoAct=%d",
					c.Visible(), c.ime.nativeHidden, c.ime.nativeVisUnknown, c.ime.nativeVisInFlight, fws1["C"].showNoActCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(GP->P->C single-flight): %v", err)
		}

		// (b) focusModalBlocker re-entering P.Activate() while M1's Activate is in flight:
		// single-flight blocks nested pw_M1.Activate() and defers re-entrant M1.Hide() cleanly.
		basePlat := newFakeRealPlatform()
		fdPlat := &modalFileDialogPlatform{fakeRealPlatform: basePlat}
		fws2 := map[string]*fakeModalScopeWindow{}
		basePlat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: basePlat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws2[opts.Title] = fw
			return fw, nil
		}
		var pendingCB func([]string, error)
		fdPlat.onOpenFilesCB = func(cb func([]string, error)) { pendingCB = cb }

		app2 := NewApp()
		err = app2.runWithPlatform(fdPlat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m1, err := a.OpenWindow(WindowOptions{
				Title: "M1", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M1: %v", err)
			}
			a.OpenFiles(context.Background(), OpenFileOptions{Parent: m1}, func([]FileHandle, error) {})
			if pendingCB == nil {
				t.Fatal("expected active file panel on M1")
			}
			fws2["M1"].activateCnt = 0
			fws2["M1"].hideCnt = 0
			actInside := -1
			fws2["M1"].onActivate = func(_ *fakeModalScopeWindow) {
				fws2["M1"].onActivate = nil
				// Re-enter P.Activate() and direct focusModalBlocker(P.modalBlock()) while M1 is in flight.
				p.Activate()
				p.focusModalBlocker(p.modalBlock())
				actInside = fws2["M1"].activateCnt
				m1.Hide()
			}
			p.Activate()
			if actInside != 1 || fws2["M1"].activateCnt != 1 || fws2["M1"].hideCnt != 1 || m1.Visible() || !m1.ime.nativeHidden || m1.ime.nativeVisInFlight {
				t.Fatalf("focusModalBlocker single-flight mismatch: actInside=%d act=%d hide=%d vis=%v nh=%v inFlight=%v",
					actInside, fws2["M1"].activateCnt, fws2["M1"].hideCnt, m1.Visible(), m1.ime.nativeHidden, m1.ime.nativeVisInFlight)
			}
			pendingCB(nil, ErrCanceled)
			basePlat.drainPosts()
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(focusModalBlocker single-flight): %v", err)
		}
	})

	t.Run("pending_parent_hide_flag_protects_activated_child_and_captures_dynamic_grandchild", func(t *testing.T) {
		// (a) Window.Hide() panicking inside settleIMEForExit before w.hidden flips true
		// leaves zero winModalPendingParentHide on children and never hides them at safepoint.
		platIME := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fwsIME := map[string]*fakeModalScopeWindow{}
		platIME.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: platIME, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fwsIME[opts.Title] = fw
			return fw, nil
		}
		appIME := NewApp()
		err := appIME.runWithPlatform(platIME, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			st := NewTextFieldState("")
			panicOnChange := false
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					if panicOnChange {
						panicOnChange = false
						panic("ime_settle_hide_boom")
					}
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()))
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			fwsIME["P"].h.Frame(platform.FrameInfo{})
			fwsIME["P"].h.FocusChanged(true)
			edID, err := p.pipeline.tree.lookupByID("ed")
			if err != nil {
				t.Fatalf("lookup ed: %v", err)
			}
			p.requestFocusNode(edID)
			fwsIME["P"].h.Frame(platform.FrameInfo{})
			fwsIME["P"].h.Frame(platform.FrameInfo{})
			if p.focus.nodeID != edID || p.ime.session.id == 0 {
				t.Fatalf("P editable not focused: focus=%v session=%d", p.focus.nodeID, p.ime.session.id)
			}
			p.sendPreedit("ni", 2)
			panicOnChange = true
			var pv any
			func() {
				defer func() { pv = recover() }()
				p.Hide()
			}()
			if pv != "ime_settle_hide_boom" {
				t.Fatalf("settleIMEForExit panic = %v, want ime_settle_hide_boom", pv)
			}
			if !p.Visible() || c.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("pre-hide IME panic must keep P visible and leave 0 pendingParentHide on C: pVis=%v cFlags=%v",
					p.Visible(), c.meta.modalFlags)
			}
			platIME.drainPosts()
			if !p.Visible() || !c.Visible() {
				t.Fatalf("safepoint wrongly hid P or C after pre-hide IME panic: pVis=%v cVis=%v", p.Visible(), c.Visible())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(settleIMEForExit panic): %v", err)
		}

		// (b) P.Hide() panicking in P.OnDismiss with no visible children leaves zero pending
		// flags, so a child later activated/opened under P survives safepoint; and (c) P.Hide()
		// panicking in P.OnDismiss with C1/C2 visible marks both pending, explicit C1.Activate()
		// rescues C1 while safepoint still hides C2.
		plat2 := newFakeRealPlatform()
		fws2 := map[string]*fakeModalScopeWindow{}
		var pDirA *Window
		plat2.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat2, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws2[opts.Title] = fw
			if opts.Title == "DirA" && pDirA != nil {
				// Trigger openWindowBody Direction A: parent transitions to hidden during NewWindow.
				pDirA.Hide()
			}
			return fw, nil
		}
		app2 := NewApp()
		var hidInAdded bool
		detachDirAHook, err := corebridge.AppBridge(app2).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "DirA" && !hidInAdded {
					for _, cur := range app2.windows {
						if cur != nil && cur.Title() == "DirA" {
							hidInAdded = true
							cur.Hide()
							break
						}
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook(DirA): %v", err)
		}
		defer detachDirAHook()
		err = app2.runWithPlatform(plat2, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// Subcase (b): no visible child during PEmpty.Hide() OnDismiss panic.
			pEmptyOv := NewState(true)
			pEmptyPanicked := false
			pEmpty, err := a.OpenWindow(WindowOptions{Title: "PEmpty"}, Func(func(cx *Cx) Element {
				var ov Element
				if pEmptyOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							pEmptyOv.Set(false)
							if !pEmptyPanicked {
								pEmptyPanicked = true
								panic("p_empty_dismiss_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open PEmpty: %v", err)
			}
			fws2["PEmpty"].h.Frame(platform.FrameInfo{})
			fws2["PEmpty"].h.FocusChanged(true)
			var pvEmpty any
			func() {
				defer func() { pvEmpty = recover() }()
				pEmpty.Hide()
			}()
			if pvEmpty != "p_empty_dismiss_boom" {
				t.Fatalf("PEmpty.Hide panic = %v, want p_empty_dismiss_boom", pvEmpty)
			}
			cLater, err := a.OpenWindow(WindowOptions{Title: "CLater", Parent: pEmpty}, Div())
			if err != nil {
				t.Fatalf("open CLater: %v", err)
			}
			cLater.Activate()
			plat2.drainPosts()
			if !cLater.Visible() || cLater.ime.nativeHidden {
				t.Fatalf("safepoint wrongly hid CLater under PEmpty: vis=%v nh=%v", cLater.Visible(), cLater.ime.nativeHidden)
			}

			// Subcase (c): P.Hide() panics in P.OnDismiss with visible children C1 and C2;
			// explicit C1.Activate() rescues C1 while safepoint hides unactivated sibling C2.
			pOv := NewState(true)
			pPanicked := false
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Func(func(cx *Cx) Element {
				var ov Element
				if pOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							pOv.Set(false)
							if !pPanicked {
								pPanicked = true
								panic("p_hide_dismiss_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			fws2["P"].h.Frame(platform.FrameInfo{})
			fws2["P"].h.FocusChanged(true)
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			var pvP any
			func() {
				defer func() { pvP = recover() }()
				p.Hide()
			}()
			if pvP != "p_hide_dismiss_boom" {
				t.Fatalf("P.Hide panic = %v, want p_hide_dismiss_boom", pvP)
			}
			if c1.meta.modalFlags&winModalPendingParentHide == 0 || c2.meta.modalFlags&winModalPendingParentHide == 0 {
				t.Fatalf("P.Hide OnDismiss panic must mark both C1/C2 pendingParentHide: c1=%v c2=%v",
					c1.meta.modalFlags, c2.meta.modalFlags)
			}
			// Explicitly activate C1 before safepoint runs: C1 clears winModalPendingParentHide.
			c1.Activate()
			if c1.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("C1.Activate did not clear winModalPendingParentHide: flags=%v", c1.meta.modalFlags)
			}
			fws2["C1"].hideCnt = 0
			plat2.drainPosts()
			if !c1.Visible() || c1.ime.nativeHidden || fws2["C1"].hideCnt != 0 {
				t.Fatalf("safepoint wrongly hid explicitly activated C1: vis=%v nh=%v hideCnt=%d",
					c1.Visible(), c1.ime.nativeHidden, fws2["C1"].hideCnt)
			}
			if c2.Visible() || !c2.ime.nativeHidden || c2.meta.modalFlags&winModalHiddenByParent == 0 || c2.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("safepoint did not hide unactivated sibling C2 cleanly: vis=%v nh=%v flags=%v",
					c2.Visible(), c2.ime.nativeHidden, c2.meta.modalFlags)
			}

			// Subcase (d): hiding child A's callback opens dynamic grandchild G under not-yet-hidden
			// sibling C AND explicitly activates sibling B -> G hides before C (post-order), while
			// B stays independently visible.
			pDyn, err := a.OpenWindow(WindowOptions{Title: "PDyn"}, Div())
			if err != nil {
				t.Fatalf("open PDyn: %v", err)
			}
			var bWin, cWin, gWin *Window
			var hideOrder []string
			aOv := NewState(true)
			aDismissed := false
			aWin, err := a.OpenWindow(WindowOptions{Title: "A", Parent: pDyn}, Func(func(cx *Cx) Element {
				var ov Element
				if aOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							aOv.Set(false)
							if !aDismissed {
								aDismissed = true
								bWin.Activate()
								var gerr error
								gWin, gerr = a.OpenWindow(WindowOptions{Title: "G", Parent: cWin}, Div())
								if gerr != nil {
									t.Errorf("open dynamic grandchild G: %v", gerr)
									return
								}
								fws2["G"].onHide = func(_ *fakeModalScopeWindow) { hideOrder = append(hideOrder, "G") }
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open A: %v", err)
			}
			fws2["A"].h.Frame(platform.FrameInfo{})
			fws2["A"].h.FocusChanged(true)
			bWin, err = a.OpenWindow(WindowOptions{Title: "B", Parent: pDyn}, Div())
			if err != nil {
				t.Fatalf("open B: %v", err)
			}
			cWin, err = a.OpenWindow(WindowOptions{Title: "CDyn", Parent: pDyn}, Div())
			if err != nil {
				t.Fatalf("open CDyn: %v", err)
			}
			fws2["CDyn"].onHide = func(_ *fakeModalScopeWindow) { hideOrder = append(hideOrder, "C") }
			pDyn.Hide()
			if aWin.Visible() || gWin == nil || gWin.Visible() || cWin.Visible() {
				t.Fatalf("dynamic grandchild G or sibling C missed cascade hide: aVis=%v g=%v cVis=%v",
					aWin.Visible(), gWin != nil && gWin.Visible(), cWin.Visible())
			}
			if wantOrder := []string{"G", "C"}; !slices.Equal(hideOrder, wantOrder) {
				t.Fatalf("dynamic grandchild hide order = %v, want %v", hideOrder, wantOrder)
			}
			if !bWin.Visible() || bWin.ime.nativeHidden || bWin.meta.modalFlags&(winModalHiddenByParent|winModalPendingParentHide) != 0 {
				t.Fatalf("explicitly activated sibling B was wrongly hidden: vis=%v nh=%v flags=%v",
					bWin.Visible(), bWin.ime.nativeHidden, bWin.meta.modalFlags)
			}
			if gWin.meta.modalFlags&winModalHiddenByParent == 0 || gWin.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("dynamic grandchild G modal flags = %v, want hiddenByParent only", gWin.meta.modalFlags)
			}

			// Subcase (e): Direction A openWindowBody skips redundant second native Hide when
			// notifyWindowAdded callback already hid the newly opened window.
			pDirA, err = a.OpenWindow(WindowOptions{Title: "PDirA"}, Div())
			if err != nil {
				t.Fatalf("open PDirA: %v", err)
			}
			dirA, err := a.OpenWindow(WindowOptions{Title: "DirA", Parent: pDirA}, Div())
			if err != nil {
				t.Fatalf("open DirA: %v", err)
			}
			if !hidInAdded || dirA.Visible() || fws2["DirA"].hideCnt != 1 {
				t.Fatalf("Direction A emitted redundant native Hide: hidInAdded=%v vis=%v hideCnt=%d",
					hidInAdded, dirA.Visible(), fws2["DirA"].hideCnt)
			}

			// Subcase (f): P.Hide() OnDismiss panic marks visible child C pendingParentHide,
			// then P.Activate() clears pendingParentHide across P's visible subtree immediately
			// so safepoint leaves C visible with zero stale flags.
			pRevOv := NewState(true)
			pRevPanicked := false
			pRev, err := a.OpenWindow(WindowOptions{Title: "PRev"}, Func(func(cx *Cx) Element {
				var ov Element
				if pRevOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							pRevOv.Set(false)
							if !pRevPanicked {
								pRevPanicked = true
								panic("p_rev_dismiss_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open PRev: %v", err)
			}
			fws2["PRev"].h.Frame(platform.FrameInfo{})
			fws2["PRev"].h.FocusChanged(true)
			cRev, err := a.OpenWindow(WindowOptions{Title: "CRev", Parent: pRev}, Div())
			if err != nil {
				t.Fatalf("open CRev: %v", err)
			}
			var pvRev any
			func() {
				defer func() { pvRev = recover() }()
				pRev.Hide()
			}()
			if pvRev != "p_rev_dismiss_boom" {
				t.Fatalf("PRev.Hide panic = %v, want p_rev_dismiss_boom", pvRev)
			}
			if cRev.meta.modalFlags&winModalPendingParentHide == 0 {
				t.Fatalf("expected CRev pendingParentHide after PRev.Hide panic, flags=%v", cRev.meta.modalFlags)
			}
			// Re-activate PRev before safepoint runs: PRev.Activate clears CRev's pendingParentHide immediately.
			pRev.Activate()
			if cRev.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("PRev.Activate did not clear CRev pendingParentHide immediately: flags=%v", cRev.meta.modalFlags)
			}
			fws2["CRev"].hideCnt = 0
			plat2.drainPosts()
			if !cRev.Visible() || cRev.ime.nativeHidden || fws2["CRev"].hideCnt != 0 || cRev.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("safepoint wrongly hid CRev under visible PRev: vis=%v nh=%v hideCnt=%d flags=%v",
					cRev.Visible(), cRev.ime.nativeHidden, fws2["CRev"].hideCnt, cRev.meta.modalFlags)
			}

			// Subcase (g): outer PDrain.Hide() enters flushNativeLifecycle -> pw_PDrain.Hide()
			// callback re-activates PDrain & CDrain, then runs a recovered nested PDrain.Hide()
			// that panics in OnDismiss (leaving CDrain pendingParentHide) -> outer
			// flushNativeLifecycleStep hits drainPendingParentHideSubtree synchronously.
			pDrainOv := NewState(true)
			pDrainBoom := false
			pDrain, err := a.OpenWindow(WindowOptions{Title: "PDrain"}, Func(func(cx *Cx) Element {
				var ov Element
				if pDrainOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							pDrainOv.Set(false)
							if pDrainBoom {
								pDrainBoom = false
								panic("p_drain_nested_hide_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open PDrain: %v", err)
			}
			// Frame mounts the overlay without focusing PDrain, so the initial PDrain.Hide()
			// preserves the overlay until the onHide callback focuses PDrain.
			fws2["PDrain"].h.Frame(platform.FrameInfo{})
			cDrain, err := a.OpenWindow(WindowOptions{Title: "CDrain", Parent: pDrain}, Div())
			if err != nil {
				t.Fatalf("open CDrain: %v", err)
			}
			var recoveredDrainPanic any
			drainHookRan := false
			fws2["PDrain"].onHide = func(_ *fakeModalScopeWindow) {
				if drainHookRan {
					return
				}
				drainHookRan = true
				pDrain.Activate()
				cDrain.Activate()
				pDrain.setActive(true)
				pDrainBoom = true
				func() {
					defer func() { recoveredDrainPanic = recover() }()
					pDrain.Hide()
				}()
			}
			pDrain.Hide()
			if !drainHookRan || recoveredDrainPanic != "p_drain_nested_hide_boom" {
				t.Fatalf("nested drain hook did not run/recover as expected: ran=%v pv=%v", drainHookRan, recoveredDrainPanic)
			}
			if pDrain.Visible() || cDrain.Visible() || !cDrain.ime.nativeHidden ||
				cDrain.meta.modalFlags&winModalHiddenByParent == 0 ||
				cDrain.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("outer flushNativeLifecycleStep did not drain pendingParentHide synchronously: pVis=%v cVis=%v cNH=%v cFlags=%v",
					pDrain.Visible(), cDrain.Visible(), cDrain.ime.nativeHidden, cDrain.meta.modalFlags)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(pendingParentHide matrix): %v", err)
		}
	})

	t.Run("close_requests_reset_safepoint_circuit_breaker_on_veto_and_commit", func(t *testing.T) {
		// (a) Real handleCloseRequested resets 4-panic circuit breaker both when OnCloseRequest
		// vetoes close and when it commits close.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var otherSawReset, mSawReset bool
			other, err := a.OpenWindow(WindowOptions{
				Title: "Other",
				OnCloseRequest: func(*Cx) bool {
					// Verify reset happened at handleCloseRequested entry, before veto Activate.
					otherSawReset = a.modal.safepointConsecPanics == 0 && a.modal.safepointSched()
					return false
				},
			}, Div())
			if err != nil {
				t.Fatalf("open Other: %v", err)
			}
			_ = other
			allowClose := false
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
				OnCloseRequest: func(*Cx) bool {
					mSawReset = a.modal.safepointConsecPanics == 0 && a.modal.safepointSched()
					return allowClose
				},
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			boomEnabled := true
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if boomEnabled && scope == platform.ModalBlockNone {
					panic("close_req_breaker_boom")
				}
			}
			tripBreaker := func() {
				var pvInit any
				func() {
					defer func() { pvInit = recover() }()
					m.Hide()
				}()
				if pvInit != "close_req_breaker_boom" {
					t.Fatalf("trip hide panic = %v, want close_req_breaker_boom", pvInit)
				}
				for range maxModalSafepointPanicRetries {
					var pv any
					func() {
						defer func() { pv = recover() }()
						plat.drainPosts()
					}()
					if pv != "close_req_breaker_boom" {
						t.Fatalf("trip safepoint panic = %v, want close_req_breaker_boom", pv)
					}
				}
				if a.modal.safepointConsecPanics != maxModalSafepointPanicRetries || a.modal.safepointSched() {
					t.Fatalf("breaker failed to trip: consec=%d sched=%v", a.modal.safepointConsecPanics, a.modal.safepointSched())
				}
			}

			// First trip -> vetoed CloseRequested on unrelated Other resets budget at entry
			// (before veto's Activate), reschedules safepoint, and heals P's stale block scope.
			tripBreaker()
			if p.platModalBlockScope() == platform.ModalBlockNone {
				t.Fatalf("expected stale blocked scope on P after trip, got %v", p.platModalBlockScope())
			}
			boomEnabled = false
			if allowed := fws["Other"].h.CloseRequested(); allowed {
				t.Fatal("expected Other CloseRequested veto")
			}
			if !otherSawReset || a.modal.safepointConsecPanics != 0 || !a.modal.safepointSched() {
				t.Fatalf("vetoed CloseRequested did not reset breaker at entry: sawReset=%v consec=%d sched=%v",
					otherSawReset, a.modal.safepointConsecPanics, a.modal.safepointSched())
			}
			plat.drainPosts()
			if p.platModalBlockScope() != platform.ModalBlockNone || p.isModalBlocked() || a.modal.syncDirty() || a.modal.reconcileDirty() {
				t.Fatalf("safepoint after veto reset did not heal P: scope=%v blocked=%v sync=%v rec=%v",
					p.platModalBlockScope(), p.isModalBlocked(), a.modal.syncDirty(), a.modal.reconcileDirty())
			}

			// Re-show M, trip breaker again -> committed CloseRequested on M resets budget at entry,
			// clears pendingActivate, and closes M cleanly.
			m.Activate()
			boomEnabled = true
			tripBreaker()
			boomEnabled = false
			allowClose = true
			m.ime.pendingActivate = true
			if allowed := fws["M"].h.CloseRequested(); !allowed {
				t.Fatal("expected CloseRequested allowed when allowClose=true")
			}
			if !mSawReset || m.ime.pendingActivate || a.modal.safepointConsecPanics != 0 {
				t.Fatalf("committed CloseRequested did not clear pendingActivate/reset budget: sawReset=%v pendAct=%v consec=%d",
					mSawReset, m.ime.pendingActivate, a.modal.safepointConsecPanics)
			}
			fws["M"].h.Closed()
			plat.drainPosts()
			if !m.closed || p.platModalBlockScope() != platform.ModalBlockNone || p.isModalBlocked() || a.modal.syncDirty() || a.modal.reconcileDirty() {
				t.Fatalf("post CloseRequested close state mismatch: mClosed=%v scope=%v pBlocked=%v sync=%v rec=%v",
					m.closed, p.platModalBlockScope(), p.isModalBlocked(), a.modal.syncDirty(), a.modal.reconcileDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(real CloseRequested breaker reset): %v", err)
		}

		// (b) Headless RequestClose resets 4-panic circuit breaker on both veto and commit.
		appH := NewApp()
		defer appH.closeApp()
		pOv := NewState(true)
		boomH := false
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PH", Width: 200, Height: 120,
			VerifyIncremental: true, VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if pOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10}, DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							if boomH {
								panic("headless_req_close_breaker_boom")
							}
							pOv.Set(false)
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}),
		})
		pH.Frame()
		allowH := false
		mH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "MH", Parent: pH.win,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			VerifyIncremental: true, VerifyIncrementalSet: true,
			Root: Div(),
		})
		var mHSawReset bool
		mH.win.meta.onCloseRequest = func(*Cx) bool {
			// Verify reset happened at RequestClose entry, before veto Activate.
			mHSawReset = appH.modal.safepointConsecPanics == 0 && appH.modal.safepointSched()
			return allowH
		}
		t.Cleanup(func() {
			for _, hc := range []*headlessCore{pH, mH} {
				if hc != nil && hc.win != nil && hc.win.pipeline != nil && hc.win.pipeline.lastVerifyErr != nil {
					t.Errorf("headless %q recorded sticky incremental verify error: %v", hc.win.Title(), hc.win.pipeline.lastVerifyErr)
				}
			}
		})
		// Arm overlay dismiss panic during syncModalState by hiding mH, reopening overlay, then re-activating mH.
		mH.win.Hide()
		pOv.Set(true)
		pH.Frame()
		boomH = true
		var pvHInit any
		func() {
			defer func() { pvHInit = recover() }()
			mH.win.Activate()
		}()
		if pvHInit != "headless_req_close_breaker_boom" {
			t.Fatalf("headless initial panic = %v, want headless_req_close_breaker_boom", pvHInit)
		}
		for range maxModalSafepointPanicRetries {
			var pv any
			func() {
				defer func() { pv = recover() }()
				mH.Frame()
			}()
			if pv != "headless_req_close_breaker_boom" {
				t.Fatalf("headless safepoint panic = %v, want headless_req_close_breaker_boom", pv)
			}
		}
		if appH.modal.safepointConsecPanics != maxModalSafepointPanicRetries || appH.modal.safepointSched() {
			t.Fatalf("headless breaker failed to trip: consec=%d sched=%v",
				appH.modal.safepointConsecPanics, appH.modal.safepointSched())
		}
		if pH.win.meta.modalFlags&winModalBlocked != 0 {
			t.Fatalf("expected P local winModalBlocked still unset after headless trip: flags=%v", pH.win.meta.modalFlags)
		}
		boomH = false
		mH.RequestClose() // vetoed (allowH == false)
		if !mHSawReset || appH.modal.safepointConsecPanics != 0 || !appH.modal.safepointSched() || mH.closed {
			t.Fatalf("headless vetoed RequestClose did not reset breaker at entry: sawReset=%v consec=%d sched=%v mClosed=%v",
				mHSawReset, appH.modal.safepointConsecPanics, appH.modal.safepointSched(), mH.closed)
		}
		mH.Frame()
		if pH.win.meta.modalFlags&winModalBlocked == 0 || !pH.Blocked() || appH.modal.syncDirty() || appH.modal.reconcileDirty() {
			t.Fatalf("headless safepoint after veto reset did not block P: flags=%v blocked=%v sync=%v rec=%v",
				pH.win.meta.modalFlags, pH.Blocked(), appH.modal.syncDirty(), appH.modal.reconcileDirty())
		}
		allowH = true
		mH.RequestClose()
		if !mH.closed || pH.Blocked() {
			t.Fatalf("headless committed RequestClose failed: mClosed=%v pBlocked=%v", mH.closed, pH.Blocked())
		}
		pH.Frame()
		if err := pH.VerifyIncremental(); err != nil {
			t.Fatalf("pH VerifyIncremental after RequestClose: %v", err)
		}
	})

	t.Run("safepoint_native_barrier_panic_after_reentrant_activate_clears_pending_activate", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, err := a.OpenWindow(WindowOptions{Title: "W"}, Div())
			if err != nil {
				t.Fatalf("open W: %v", err)
			}
			w.Hide()
			w.ime.nativeHidden = false
			fws["W"].activateCnt = 0
			fws["W"].showNoActCnt = 0
			fws["W"].onHide = func(_ *fakeModalScopeWindow) {
				fws["W"].onHide = nil
				w.Activate()
				panic("safepoint_barrier_hide_boom")
			}
			a.modal.setReconcileDirty()
			a.scheduleModalSyncSafepoint()
			var pv any
			func() {
				defer func() { pv = recover() }()
				plat.drainPosts()
			}()
			if pv != "safepoint_barrier_hide_boom" {
				t.Fatalf("safepoint barrier panic = %v, want safepoint_barrier_hide_boom", pv)
			}
			// syncNativeVisibilityUnderBarrier's !completed defer must run onConvergencePanic,
			// clearing pendingActivate while preserving nativeVisUnknown + safepoint scheduling.
			if w.ime.pendingActivate || !w.ime.nativeVisUnknown || !a.modal.reconcileDirty() || !a.modal.safepointSched() {
				t.Fatalf("post barrier panic state = (pendAct=%v unk=%v rec=%v sched=%v), want false/true/true/true",
					w.ime.pendingActivate, w.ime.nativeVisUnknown, a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			// Next safepoint tick must reconcile via non-activating reveal (not stale Activate).
			plat.drainPosts()
			if !w.Visible() || w.ime.nativeHidden || w.ime.nativeVisUnknown || fws["W"].showNoActCnt != 1 || fws["W"].activateCnt != 0 {
				t.Fatalf("post-recovery W state = (vis=%v nh=%v unk=%v showNoAct=%d act=%d), want true/false/false/1/0",
					w.Visible(), w.ime.nativeHidden, w.ime.nativeVisUnknown, fws["W"].showNoActCnt, fws["W"].activateCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("escaped_grandchild_and_mid_parent_firewall_block_hide_cascade", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// (a) P -> C -> {GC1, GC2}: hiding GC1 explicitly activates GC2; hidePendingDescendantTreeWithGuard
			// must NOT re-mark GC2 pendingParentHide or hide it while still hiding C and P cleanly.
			p1, err := a.OpenWindow(WindowOptions{Title: "P1"}, Div())
			if err != nil {
				t.Fatalf("open P1: %v", err)
			}
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p1}, Div())
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			var gc2 *Window
			gc1Ov := NewState(true)
			gc1Dismissed := false
			gc1, err := a.OpenWindow(WindowOptions{Title: "GC1", Parent: c1}, Func(func(cx *Cx) Element {
				var ov Element
				if gc1Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gc1Ov.Set(false)
							if !gc1Dismissed {
								gc1Dismissed = true
								gc2.Activate()
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open GC1: %v", err)
			}
			fws["GC1"].h.Frame(platform.FrameInfo{})
			fws["GC1"].h.FocusChanged(true)
			gc2, err = a.OpenWindow(WindowOptions{Title: "GC2", Parent: c1}, Div())
			if err != nil {
				t.Fatalf("open GC2: %v", err)
			}
			fws["GC2"].hideCnt = 0
			p1.Hide()
			if !gc1Dismissed || p1.Visible() || c1.Visible() || gc1.Visible() {
				t.Fatalf("P1/C1/GC1 did not hide: dismissed=%v p1=%v c1=%v gc1=%v",
					gc1Dismissed, p1.Visible(), c1.Visible(), gc1.Visible())
			}
			if !gc2.Visible() || gc2.ime.nativeHidden || fws["GC2"].hideCnt != 0 ||
				gc2.meta.modalFlags&(winModalHiddenByParent|winModalPendingParentHide) != 0 {
				t.Fatalf("explicitly activated GC2 was wrongly re-marked/hidden: vis=%v nh=%v hideCnt=%d flags=%v",
					gc2.Visible(), gc2.ime.nativeHidden, fws["GC2"].hideCnt, gc2.meta.modalFlags)
			}

			// (b) GP -> P -> {C0, C1} (zero panic): hiding C0's OnDismiss explicitly activates mid-parent P.
			// P clears pendingParentHide across P's visible subtree, restores C0, and acts as an escape
			// firewall so P, C0, and C1 all stay visible with zero stale pendingParentHide flags.
			gp2, err := a.OpenWindow(WindowOptions{Title: "GP2"}, Div())
			if err != nil {
				t.Fatalf("open GP2: %v", err)
			}
			p2, err := a.OpenWindow(WindowOptions{Title: "P2", Parent: gp2}, Div())
			if err != nil {
				t.Fatalf("open P2: %v", err)
			}
			c0Ov := NewState(true)
			c0Dismissed := false
			c0, err := a.OpenWindow(WindowOptions{Title: "C0", Parent: p2}, Func(func(cx *Cx) Element {
				var ov Element
				if c0Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							c0Ov.Set(false)
							if !c0Dismissed {
								c0Dismissed = true
								p2.Activate()
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C0: %v", err)
			}
			fws["C0"].h.Frame(platform.FrameInfo{})
			fws["C0"].h.FocusChanged(true)
			c1b, err := a.OpenWindow(WindowOptions{Title: "C1b", Parent: p2}, Div())
			if err != nil {
				t.Fatalf("open C1b: %v", err)
			}
			fws["C1b"].hideCnt = 0
			gp2.Hide()
			if !c0Dismissed || gp2.Visible() {
				t.Fatalf("GP2 hide setup mismatch: c0Dismissed=%v gp2Vis=%v", c0Dismissed, gp2.Visible())
			}
			for _, w := range []*Window{p2, c0, c1b} {
				if !w.Visible() || w.ime.nativeHidden || w.meta.modalFlags&(winModalHiddenByParent|winModalPendingParentHide) != 0 {
					t.Fatalf("mid-parent firewall failed for %q: vis=%v nh=%v flags=%v",
						w.Title(), w.Visible(), w.ime.nativeHidden, w.meta.modalFlags)
				}
			}
			if fws["C1b"].hideCnt != 0 {
				t.Fatalf("C1b under escaped mid-parent P2 received native Hide x%d", fws["C1b"].hideCnt)
			}

			// (c) GP3 -> P3 -> C3: GP3.Hide() panics in OnDismiss, then P3.Activate() rescues P3
			// before safepoint -> clears pendingParentHide on both P3 and C3 immediately; safepoint
			// neither hides nor flashes C3.
			gp3Ov := NewState(true)
			gp3Panicked := false
			gp3, err := a.OpenWindow(WindowOptions{Title: "GP3"}, Func(func(cx *Cx) Element {
				var ov Element
				if gp3Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gp3Ov.Set(false)
							if !gp3Panicked {
								gp3Panicked = true
								panic("gp3_firewall_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open GP3: %v", err)
			}
			fws["GP3"].h.Frame(platform.FrameInfo{})
			fws["GP3"].h.FocusChanged(true)
			p3, err := a.OpenWindow(WindowOptions{Title: "P3", Parent: gp3}, Div())
			if err != nil {
				t.Fatalf("open P3: %v", err)
			}
			c3, err := a.OpenWindow(WindowOptions{Title: "C3", Parent: p3}, Div())
			if err != nil {
				t.Fatalf("open C3: %v", err)
			}
			var pv3 any
			func() {
				defer func() { pv3 = recover() }()
				gp3.Hide()
			}()
			if pv3 != "gp3_firewall_boom" {
				t.Fatalf("GP3.Hide panic = %v, want gp3_firewall_boom", pv3)
			}
			if p3.meta.modalFlags&winModalPendingParentHide == 0 || c3.meta.modalFlags&winModalPendingParentHide == 0 {
				t.Fatalf("expected P3/C3 pendingParentHide after GP3 panic: p3=%v c3=%v", p3.meta.modalFlags, c3.meta.modalFlags)
			}
			fws["C3"].hideCnt = 0
			fws["C3"].showNoActCnt = 0
			p3.Activate()
			if p3.meta.modalFlags&winModalPendingParentHide != 0 || c3.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("P3.Activate did not clear P3/C3 pendingParentHide: p3=%v c3=%v", p3.meta.modalFlags, c3.meta.modalFlags)
			}
			plat.drainPosts()
			if !p3.Visible() || !c3.Visible() || fws["C3"].hideCnt != 0 || fws["C3"].showNoActCnt != 0 {
				t.Fatalf("safepoint hid or flashed C3 after P3.Activate: p3=%v c3=%v hide=%d showNoAct=%d",
					p3.Visible(), c3.Visible(), fws["C3"].hideCnt, fws["C3"].showNoActCnt)
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}

		// (d) Headless birth inheritance of winModalPendingParentHide + mid-parent Activate clearing.
		appH := NewApp()
		defer appH.closeApp()
		gpHOv := NewState(true)
		gpHPanicked := false
		gpH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "GPH", Width: 200, Height: 120,
			VerifyIncremental: true, VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if gpHOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gpHOv.Set(false)
							if !gpHPanicked {
								gpHPanicked = true
								panic("gph_birth_inherit_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}),
		})
		gpH.Frame()
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PH", Parent: gpH.win,
			VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
		})
		var pvH any
		func() {
			defer func() { pvH = recover() }()
			gpH.win.Hide()
		}()
		if pvH != "gph_birth_inherit_boom" {
			t.Fatalf("gpH.Hide panic = %v, want gph_birth_inherit_boom", pvH)
		}
		if pH.win.meta.modalFlags&winModalPendingParentHide == 0 {
			t.Fatalf("expected pH pendingParentHide after gpH panic, flags=%v", pH.win.meta.modalFlags)
		}
		// (d1) Observe birth inheritance of winModalPendingParentHide inside OnWindowAdded
		// (before newHeadlessFromConfig's trailing Frame() drains the queued safepoint),
		// then verify safepoint hides both pH and the newborn child.
		var cNewHideBornPending bool
		detachBirthHook, err := corebridge.AppBridge(appH).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "CNewHideH" {
					for _, cur := range appH.windows {
						if cur != nil && cur.Title() == "CNewHideH" {
							cNewHideBornPending = cur.Visible() && cur.meta.modalFlags&winModalPendingParentHide != 0
							break
						}
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook(CNewHideH): %v", err)
		}
		cNewHideH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "CNewHideH", Parent: pH.win,
			VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
		})
		detachBirthHook()
		if !cNewHideBornPending {
			t.Fatal("headless newborn child under pendingParentHide parent did not inherit flag at birth")
		}
		if pH.win.Visible() || cNewHideH.win.Visible() || cNewHideH.win.meta.modalFlags&winModalHiddenByParent == 0 {
			t.Fatalf("safepoint did not hide pH and newborn child: pH=%v cNew=%v flags=%v",
				pH.win.Visible(), cNewHideH.win.Visible(), cNewHideH.win.meta.modalFlags)
		}

		// (d2) Re-arm gpH panic, open CNewEscH whose OnWindowAdded activates pH before safepoint ->
		// pH.Activate clears pendingParentHide on both pH and newborn CNewEscH so both survive Frame().
		gpH.win.Activate()
		gpHOv.Set(true)
		gpHPanicked = false
		gpH.Frame()
		var pvH2 any
		func() {
			defer func() { pvH2 = recover() }()
			gpH.win.Hide()
		}()
		if pvH2 != "gph_birth_inherit_boom" {
			t.Fatalf("gpH second Hide panic = %v, want gph_birth_inherit_boom", pvH2)
		}
		var cNewEscBornPending, cNewEscClearedOnActivate bool
		detachEscHook, err := corebridge.AppBridge(appH).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "CNewEscH" {
					for _, cur := range appH.windows {
						if cur != nil && cur.Title() == "CNewEscH" {
							cNewEscBornPending = cur.Visible() && cur.meta.modalFlags&winModalPendingParentHide != 0
							pH.win.Activate()
							cNewEscClearedOnActivate = pH.win.meta.modalFlags&winModalPendingParentHide == 0 &&
								cur.meta.modalFlags&winModalPendingParentHide == 0
							break
						}
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook(CNewEscH): %v", err)
		}
		cNewEscH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "CNewEscH", Parent: pH.win,
			VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
		})
		detachEscHook()
		if !cNewEscBornPending || !cNewEscClearedOnActivate {
			t.Fatalf("headless birth/escape mismatch: born=%v cleared=%v", cNewEscBornPending, cNewEscClearedOnActivate)
		}
		if !pH.win.Visible() || !cNewEscH.win.Visible() || cNewEscH.win.meta.modalFlags&winModalPendingParentHide != 0 {
			t.Fatalf("headless safepoint hid escaped subtree: pH=%v cNewEsc=%v flags=%v",
				pH.win.Visible(), cNewEscH.win.Visible(), cNewEscH.win.meta.modalFlags)
		}
	})

	t.Run("dynamic_grandchildren_inherit_pending_parent_hide_and_clear_on_parent_restore", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		var escParent *Window
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			if opts.Title == "GCEsc" && escParent != nil {
				// Parent clears pendingParentHide while remaining visible during NewWindow callbacks.
				escParent.Activate()
			}
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// (a) P -> C -> GC1: hiding GC1 opens dynamic grandchildren GC2 and GC3 under C.
			// Both inherit winModalPendingParentHide at birth and hide in post-order before C.
			p1, err := a.OpenWindow(WindowOptions{Title: "P1"}, Div())
			if err != nil {
				t.Fatalf("open P1: %v", err)
			}
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p1}, Div())
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			var gc2, gc3 *Window
			var gc2BornPending, gc3BornPending bool
			var hideOrder []string
			fws["C1"].onHide = func(_ *fakeModalScopeWindow) { hideOrder = append(hideOrder, "C1") }
			gc1Ov := NewState(true)
			gc1Dismissed := false
			gc1, err := a.OpenWindow(WindowOptions{Title: "GC1", Parent: c1}, Func(func(cx *Cx) Element {
				var ov Element
				if gc1Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gc1Ov.Set(false)
							if !gc1Dismissed {
								gc1Dismissed = true
								var oerr error
								gc2, oerr = a.OpenWindow(WindowOptions{Title: "GC2", Parent: c1}, Div())
								if oerr != nil {
									t.Errorf("open GC2: %v", oerr)
									return
								}
								gc2BornPending = gc2.meta.modalFlags&winModalPendingParentHide != 0
								fws["GC2"].onHide = func(_ *fakeModalScopeWindow) { hideOrder = append(hideOrder, "GC2") }
								gc3, oerr = a.OpenWindow(WindowOptions{Title: "GC3", Parent: c1}, Div())
								if oerr != nil {
									t.Errorf("open GC3: %v", oerr)
									return
								}
								gc3BornPending = gc3.meta.modalFlags&winModalPendingParentHide != 0
								fws["GC3"].onHide = func(_ *fakeModalScopeWindow) { hideOrder = append(hideOrder, "GC3") }
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open GC1: %v", err)
			}
			fws["GC1"].h.Frame(platform.FrameInfo{})
			fws["GC1"].h.FocusChanged(true)
			p1.Hide()
			if !gc2BornPending || !gc3BornPending {
				t.Fatalf("dynamic grandchildren did not inherit pendingParentHide at birth: gc2=%v gc3=%v",
					gc2BornPending, gc3BornPending)
			}
			for _, w := range []*Window{p1, c1, gc1, gc2, gc3} {
				if w == nil || w.Visible() || !w.ime.nativeHidden || w.meta.modalFlags&winModalPendingParentHide != 0 {
					t.Fatalf("window %v did not hide cleanly: vis=%v nh=%v flags=%v",
						w, w != nil && w.Visible(), w != nil && w.ime.nativeHidden, w.meta.modalFlags)
				}
			}
			if want := []string{"GC2", "GC3", "C1"}; !slices.Equal(hideOrder, want) {
				t.Fatalf("dynamic grandchild hide order = %v, want %v", hideOrder, want)
			}

			// (b) P2 -> C2 -> GC1b: hiding GC1b opens GC2b and GC3b under C2;
			// hiding GC2b calls P2.Activate() to restore P2 -> hideSubtreeByParent defer clears
			// pendingParentHide on dynamically opened GC3b too, leaving zero stale flags.
			p2, err := a.OpenWindow(WindowOptions{Title: "P2"}, Div())
			if err != nil {
				t.Fatalf("open P2: %v", err)
			}
			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p2}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			var gc2b, gc3b *Window
			gc2bRestoredP2 := false
			gc1bOv := NewState(true)
			gc1bDismissed := false
			gc1b, err := a.OpenWindow(WindowOptions{Title: "GC1b", Parent: c2}, Func(func(cx *Cx) Element {
				var ov Element
				if gc1bOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gc1bOv.Set(false)
							if !gc1bDismissed {
								gc1bDismissed = true
								var oerr error
								gc2b, oerr = a.OpenWindow(WindowOptions{Title: "GC2b", Parent: c2}, Div())
								if oerr != nil {
									t.Errorf("open GC2b: %v", oerr)
									return
								}
								fws["GC2b"].onHide = func(_ *fakeModalScopeWindow) {
									if !gc2bRestoredP2 {
										gc2bRestoredP2 = true
										p2.Activate()
									}
								}
								gc3b, oerr = a.OpenWindow(WindowOptions{Title: "GC3b", Parent: c2}, Div())
								if oerr != nil {
									t.Errorf("open GC3b: %v", oerr)
									return
								}
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open GC1b: %v", err)
			}
			fws["GC1b"].h.Frame(platform.FrameInfo{})
			fws["GC1b"].h.FocusChanged(true)
			p2.Hide()
			if !gc2bRestoredP2 || gc2b == nil || gc3b == nil {
				t.Fatalf("GC2b restore callback did not fire: restored=%v gc2b=%v gc3b=%v", gc2bRestoredP2, gc2b, gc3b)
			}
			for _, w := range []*Window{p2, c2, gc1b, gc2b, gc3b} {
				if !w.Visible() || w.ime.nativeHidden || w.meta.modalFlags&(winModalHiddenByParent|winModalPendingParentHide) != 0 {
					t.Fatalf("window %q retained stale flags or stayed hidden after P2 restore: vis=%v nh=%v flags=%v",
						w.Title(), w.Visible(), w.ime.nativeHidden, w.meta.modalFlags)
				}
			}

			// (c) OpenWindow callback clears parent's pendingParentHide before commit:
			// openWindowBody clears the newborn child's inherited pendingParentHide before appending.
			p3Ov := NewState(true)
			p3Panicked := false
			p3, err := a.OpenWindow(WindowOptions{Title: "P3"}, Func(func(cx *Cx) Element {
				var ov Element
				if p3Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							p3Ov.Set(false)
							if !p3Panicked {
								p3Panicked = true
								panic("p3_open_clear_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open P3: %v", err)
			}
			fws["P3"].h.Frame(platform.FrameInfo{})
			fws["P3"].h.FocusChanged(true)
			escParent, err = a.OpenWindow(WindowOptions{Title: "CEsc", Parent: p3}, Div())
			if err != nil {
				t.Fatalf("open CEsc: %v", err)
			}
			var pv3 any
			func() {
				defer func() { pv3 = recover() }()
				p3.Hide()
			}()
			if pv3 != "p3_open_clear_boom" {
				t.Fatalf("P3.Hide panic = %v, want p3_open_clear_boom", pv3)
			}
			if escParent.meta.modalFlags&winModalPendingParentHide == 0 {
				t.Fatalf("expected CEsc pendingParentHide before GCEsc open, flags=%v", escParent.meta.modalFlags)
			}
			gcEsc, err := a.OpenWindow(WindowOptions{Title: "GCEsc", Parent: escParent}, Div())
			if err != nil {
				t.Fatalf("open GCEsc: %v", err)
			}
			if !gcEsc.Visible() || gcEsc.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("GCEsc kept stale pendingParentHide after parent escaped in NewWindow: vis=%v flags=%v",
					gcEsc.Visible(), gcEsc.meta.modalFlags)
			}
			plat.drainPosts()
			if !escParent.Visible() || !gcEsc.Visible() {
				t.Fatalf("safepoint hid escaped CEsc/GCEsc: cEsc=%v gcEsc=%v", escParent.Visible(), gcEsc.Visible())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("pending_sibling_blur_flush_does_not_spin_or_schedule_spurious_safepoint", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			var c2 *Window
			var blurChecked bool
			var c2HasPendingSubtree, recDirtyAfterBlur, schedAfterBlur bool
			var postsDeltaAfterBlur int
			c1Ov := NewState(true)
			c1, err := a.OpenWindow(WindowOptions{Title: "C1", Parent: p}, Func(func(cx *Cx) Element {
				var ov Element
				if c1Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							c1Ov.Set(false)
							if !blurChecked {
								blurChecked = true
								// C2 is still visible with winModalPendingParentHide set.
								// Blurring C2 runs flushNativeLifecycle and must exit immediately
								// without 16-step spin, reconcileDirty, or spurious safepoint post.
								postsBefore := plat.postCalls
								fws["C2"].h.FocusChanged(false)
								c2HasPendingSubtree = c2.hasPendingParentHideSubtree()
								recDirtyAfterBlur = a.modal.reconcileDirty()
								schedAfterBlur = a.modal.safepointSched()
								postsDeltaAfterBlur = plat.postCalls - postsBefore
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open C1: %v", err)
			}
			fws["C1"].h.Frame(platform.FrameInfo{})
			fws["C1"].h.FocusChanged(true)
			c2, err = a.OpenWindow(WindowOptions{Title: "C2", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			fws["C2"].h.Frame(platform.FrameInfo{})
			fws["C2"].h.FocusChanged(true)

			p.Hide()
			if !blurChecked {
				t.Fatal("C1 OnDismiss blur check did not execute")
			}
			if c2HasPendingSubtree || recDirtyAfterBlur || schedAfterBlur || postsDeltaAfterBlur != 0 {
				t.Fatalf("blurring visible pendingParentHide sibling spun or scheduled safepoint: hasSub=%v rec=%v sched=%v postsDelta=%d",
					c2HasPendingSubtree, recDirtyAfterBlur, schedAfterBlur, postsDeltaAfterBlur)
			}
			if p.Visible() || c1.Visible() || c2.Visible() || a.modal.reconcileDirty() || a.modal.safepointSched() {
				t.Fatalf("final hide state mismatch: p=%v c1=%v c2=%v rec=%v sched=%v",
					p.Visible(), c1.Visible(), c2.Visible(), a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("safepoint_hides_pending_mid_parent_without_flashing_hidden_child", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			// (a) GP -> P -> C: GP.Hide() hides C first, then panics inside P's settleIMEForExit
			// (leaving P visible with winModalPendingParentHide and C hiddenByParent).
			// Safepoint must hide P first without restoring/flashing C (showNoActCnt == 0).
			gp, err := a.OpenWindow(WindowOptions{Title: "GP"}, Div())
			if err != nil {
				t.Fatalf("open GP: %v", err)
			}
			st := NewTextFieldState("")
			panicOnChange := false
			p, err := a.OpenWindow(WindowOptions{Title: "P", Parent: gp}, EditableText(EditableTextSpec{
				State:      st,
				LineLimits: SingleLine(),
				OnChange: func(*Cx, string) {
					if panicOnChange {
						panicOnChange = false
						panic("mid_parent_ime_settle_boom")
					}
				},
			}).ID("ed").Style(NewStyle().Width(200).Height(32).Build()))
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			c, err := a.OpenWindow(WindowOptions{Title: "C", Parent: p}, Div())
			if err != nil {
				t.Fatalf("open C: %v", err)
			}
			fws["P"].h.Frame(platform.FrameInfo{})
			fws["P"].h.FocusChanged(true)
			edID, err := p.pipeline.tree.lookupByID("ed")
			if err != nil {
				t.Fatalf("lookup ed on P: %v", err)
			}
			p.requestFocusNode(edID)
			fws["P"].h.Frame(platform.FrameInfo{})
			fws["P"].h.Frame(platform.FrameInfo{})
			p.sendPreedit("ni", 2)
			panicOnChange = true

			var pv any
			func() {
				defer func() { pv = recover() }()
				gp.Hide()
			}()
			if pv != "mid_parent_ime_settle_boom" {
				t.Fatalf("GP.Hide mid-parent IME panic = %v, want mid_parent_ime_settle_boom", pv)
			}
			if gp.Visible() || !p.Visible() || p.meta.modalFlags&winModalPendingParentHide == 0 ||
				c.Visible() || c.meta.modalFlags&winModalHiddenByParent == 0 ||
				!a.modal.reconcileDirty() || !a.modal.safepointSched() {
				t.Fatalf("post-panic GP/P/C state mismatch: gp=%v p=%v(flags=%v) c=%v(flags=%v) rec=%v sched=%v",
					gp.Visible(), p.Visible(), p.meta.modalFlags, c.Visible(), c.meta.modalFlags,
					a.modal.reconcileDirty(), a.modal.safepointSched())
			}
			fws["C"].showNoActCnt = 0
			fws["C"].activateCnt = 0
			plat.drainPosts()
			if fws["C"].showNoActCnt != 0 || fws["C"].activateCnt != 0 {
				t.Fatalf("safepoint flashed already-hidden child C: showNoAct=%d act=%d",
					fws["C"].showNoActCnt, fws["C"].activateCnt)
			}
			if p.Visible() || !p.ime.nativeHidden || p.meta.modalFlags&winModalHiddenByParent == 0 || p.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("safepoint did not hide mid-parent P cleanly: vis=%v nh=%v flags=%v",
					p.Visible(), p.ime.nativeHidden, p.meta.modalFlags)
			}
			if c.Visible() || !c.ime.nativeHidden || c.meta.modalFlags&winModalHiddenByParent == 0 || a.modal.reconcileDirty() || a.modal.syncDirty() {
				t.Fatalf("post-safepoint C/modal state mismatch: cVis=%v cNH=%v cFlags=%v rec=%v sync=%v",
					c.Visible(), c.ime.nativeHidden, c.meta.modalFlags, a.modal.reconcileDirty(), a.modal.syncDirty())
			}

			// (b) Broken chain at safepoint: GP2.Hide() OnDismiss panic marks P2 & C2 pendingParentHide;
			// native Closed() destroys P2 directly (leaving C2 with closed parent) -> safepoint sees
			// !C2.hasPendingParentHideChain() and clears stale pendingParentHide without hiding C2.
			gp2Ov := NewState(true)
			gp2Panicked := false
			gp2, err := a.OpenWindow(WindowOptions{Title: "GP2"}, Func(func(cx *Cx) Element {
				var ov Element
				if gp2Ov.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							gp2Ov.Set(false)
							if !gp2Panicked {
								gp2Panicked = true
								panic("gp2_closed_parent_chain_boom")
							}
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}))
			if err != nil {
				t.Fatalf("open GP2: %v", err)
			}
			fws["GP2"].h.Frame(platform.FrameInfo{})
			fws["GP2"].h.FocusChanged(true)
			p2, err := a.OpenWindow(WindowOptions{Title: "P2", Parent: gp2}, Div())
			if err != nil {
				t.Fatalf("open P2: %v", err)
			}
			c2, err := a.OpenWindow(WindowOptions{Title: "C2", Parent: p2}, Div())
			if err != nil {
				t.Fatalf("open C2: %v", err)
			}
			var pv2 any
			func() {
				defer func() { pv2 = recover() }()
				gp2.Hide()
			}()
			if pv2 != "gp2_closed_parent_chain_boom" {
				t.Fatalf("GP2.Hide panic = %v, want gp2_closed_parent_chain_boom", pv2)
			}
			// Simulate P2 closing while C2 survives (stale parent pointer to closed P2).
			p2.closed = true
			c2.meta.modalFlags |= winModalPendingParentHide
			fws["C2"].hideCnt = 0
			plat.drainPosts()
			if !c2.Visible() || fws["C2"].hideCnt != 0 || c2.meta.modalFlags&winModalPendingParentHide != 0 {
				t.Fatalf("safepoint did not clear broken-chain pendingParentHide on C2: vis=%v hide=%d flags=%v",
					c2.Visible(), fws["C2"].hideCnt, c2.meta.modalFlags)
			}
			p2.closed = false
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("headless_close_and_native_closed_reset_safepoint_circuit_breaker", func(t *testing.T) {
		// (a) Shared App trips 4-panic circuit breaker -> headlessCore.Close() (dev.Headless.Close)
		// resets circuit breaker budget, clears pendingActivate/pendingParentHide, and heals remaining window.
		appH := NewApp()
		defer appH.closeApp()
		pOv := NewState(true)
		boomH := false
		pH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PH", Width: 200, Height: 120,
			VerifyIncremental: true, VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if pOv.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:              &Point{X: 10, Y: 10},
						DismissOnOutsideClick: true,
						OnDismiss: func(*Cx) {
							if boomH {
								panic("headless_close_breaker_boom")
							}
							pOv.Set(false)
						},
						Content: func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
					})
				}
				return Column(Div(), ov)
			}),
		})
		pH.Frame()
		mH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "MH", Parent: pH.win,
			Kind: uint8(WindowKindDialog), Modal: uint8(WindowModalityWindow),
			VerifyIncremental: true, VerifyIncrementalSet: true,
			Root: Div(),
		})
		tripHeadless := func() {
			mH.win.Hide()
			pOv.Set(true)
			pH.Frame()
			boomH = true
			var pvInit any
			func() {
				defer func() { pvInit = recover() }()
				mH.win.Activate()
			}()
			if pvInit != "headless_close_breaker_boom" {
				t.Fatalf("headless initial panic = %v, want headless_close_breaker_boom", pvInit)
			}
			for range maxModalSafepointPanicRetries {
				var pv any
				func() {
					defer func() { pv = recover() }()
					mH.Frame()
				}()
				if pv != "headless_close_breaker_boom" {
					t.Fatalf("headless safepoint panic = %v, want headless_close_breaker_boom", pv)
				}
			}
			if appH.modal.safepointConsecPanics != maxModalSafepointPanicRetries || appH.modal.safepointSched() {
				t.Fatalf("headless breaker failed to trip: consec=%d sched=%v",
					appH.modal.safepointConsecPanics, appH.modal.safepointSched())
			}
		}

		// Open deferred-close pair before tripping the breaker so syncModalState during
		// window creation does not trigger boomH prematurely.
		pDefH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "PDefH", VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
		})
		cDefH := newHeadlessCore(corebridge.HeadlessConfig{
			App: appH, Title: "CDefH", Parent: pDefH.win,
			VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
		})

		// Subcase (a1): failed newHeadlessFromConfig rollback clears pendingActivate/pendingParentHide
		// WITHOUT resetting the 4-panic circuit breaker budget.
		tripHeadless()
		failOpenOnce := true
		detachFailHook, err := corebridge.AppBridge(appH).AttachAgentHook(&realTestAgentHook{
			onAdded: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "RollbackWin" && failOpenOnce {
					failOpenOnce = false
					for _, cur := range appH.windows {
						if cur != nil && cur.Title() == "RollbackWin" {
							cur.ime.pendingActivate = true
							cur.meta.modalFlags |= winModalPendingParentHide
							break
						}
					}
					panic("headless_open_rollback_boom")
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook(RollbackWin): %v", err)
		}
		var pvRollback any
		func() {
			defer func() { pvRollback = recover() }()
			_ = newHeadlessCore(corebridge.HeadlessConfig{
				App: appH, Title: "RollbackWin", VerifyIncremental: true, VerifyIncrementalSet: true, Root: Div(),
			})
		}()
		detachFailHook()
		if pvRollback != "headless_open_rollback_boom" {
			t.Fatalf("rollback open panic = %v, want headless_open_rollback_boom", pvRollback)
		}
		if appH.modal.safepointConsecPanics != maxModalSafepointPanicRetries || appH.modal.safepointSched() {
			t.Fatalf("rollback close wrongly reset safepoint circuit breaker: consec=%d sched=%v",
				appH.modal.safepointConsecPanics, appH.modal.safepointSched())
		}

		// Subcase (a2): deferredClose via headlessCore.Close() on a parent whose closing child
		// re-enters parent.Close() resets breaker budget and clears parent's pending flags.
		var deferredCalled bool
		detachDefHook, err := corebridge.AppBridge(appH).AttachAgentHook(&realTestAgentHook{
			onRemoved: func(w any) {
				if aw, ok := w.(corebridge.AgentWindow); ok && aw.Info().Title == "CDefH" && !deferredCalled {
					deferredCalled = true
					pDefH.win.ime.pendingActivate = true
					pDefH.win.meta.modalFlags |= winModalPendingParentHide
					// Re-enter pDefH.Close() while CDefH is in winModalClosingTree -> deferredClose.
					pDefH.Close()
				}
			},
		})
		if err != nil {
			t.Fatalf("AttachAgentHook(CDefH): %v", err)
		}
		boomH = false
		cDefH.Close()
		detachDefHook()
		if !deferredCalled || !cDefH.closed || !pDefH.closed || pDefH.win.ime.pendingActivate ||
			pDefH.win.meta.modalFlags&winModalPendingParentHide != 0 || appH.modal.safepointConsecPanics != 0 {
			t.Fatalf("headless deferredClose did not reset breaker/clear flags: called=%v cClosed=%v pClosed=%v pendAct=%v flags=%v consec=%d",
				deferredCalled, cDefH.closed, pDefH.closed, pDefH.win.ime.pendingActivate, pDefH.win.meta.modalFlags, appH.modal.safepointConsecPanics)
		}
		pH.Frame()
		if !pH.Blocked() || appH.modal.syncDirty() || appH.modal.reconcileDirty() {
			t.Fatalf("headless safepoint after deferredClose reset did not heal P: blocked=%v sync=%v rec=%v",
				pH.Blocked(), appH.modal.syncDirty(), appH.modal.reconcileDirty())
		}

		// Subcase (a3): trip breaker again, then call headlessCore.Close() directly on mH.
		tripHeadless()
		boomH = false
		mH.win.ime.pendingActivate = true
		mH.win.meta.modalFlags |= winModalPendingParentHide
		mH.Close()
		if !mH.closed || mH.win.ime.pendingActivate || mH.win.meta.modalFlags&winModalPendingParentHide != 0 ||
			appH.modal.safepointConsecPanics != 0 {
			t.Fatalf("headlessCore.Close did not reset breaker/clear flags: closed=%v pendAct=%v flags=%v consec=%d",
				mH.closed, mH.win.ime.pendingActivate, mH.win.meta.modalFlags, appH.modal.safepointConsecPanics)
		}
		pH.Frame()
		if pH.Blocked() || pH.win.meta.modalFlags&winModalBlocked != 0 || appH.modal.syncDirty() || appH.modal.reconcileDirty() {
			t.Fatalf("headless safepoint after headlessCore.Close did not unblock P: blocked=%v flags=%v sync=%v rec=%v",
				pH.Blocked(), pH.win.meta.modalFlags, appH.modal.syncDirty(), appH.modal.reconcileDirty())
		}
		if err := pH.VerifyIncremental(); err != nil {
			t.Fatalf("pH VerifyIncremental after headlessCore.Close: %v", err)
		}

		// (b) Real window direct native handleClosed() after 4-panic circuit breaker resets
		// budget, clears pendingActivate/pendingParentHide, and heals remaining window.
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		fws := map[string]*fakeModalScopeWindow{}
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeModalScopeWindow{
				fakeRealWindow: &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1},
				name:           opts.Title,
			}
			fws[opts.Title] = fw
			return fw, nil
		}
		app := NewApp()
		err = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			p, err := a.OpenWindow(WindowOptions{Title: "P"}, Div())
			if err != nil {
				t.Fatalf("open P: %v", err)
			}
			m, err := a.OpenWindow(WindowOptions{
				Title: "M", Parent: p, Kind: WindowKindDialog, Modal: WindowModalityWindow,
			}, Div())
			if err != nil {
				t.Fatalf("open M: %v", err)
			}
			boomEnabled := true
			fws["P"].onSetScope = func(_ *fakeModalScopeWindow, scope platform.ModalBlockScope) {
				if boomEnabled && scope == platform.ModalBlockNone {
					panic("native_closed_breaker_boom")
				}
			}
			var pvInit any
			func() {
				defer func() { pvInit = recover() }()
				m.Hide()
			}()
			if pvInit != "native_closed_breaker_boom" {
				t.Fatalf("initial hide panic = %v, want native_closed_breaker_boom", pvInit)
			}
			for range maxModalSafepointPanicRetries {
				var pv any
				func() {
					defer func() { pv = recover() }()
					plat.drainPosts()
				}()
				if pv != "native_closed_breaker_boom" {
					t.Fatalf("safepoint panic = %v, want native_closed_breaker_boom", pv)
				}
			}
			if a.modal.safepointConsecPanics != maxModalSafepointPanicRetries || a.modal.safepointSched() {
				t.Fatalf("real breaker failed to trip: consec=%d sched=%v", a.modal.safepointConsecPanics, a.modal.safepointSched())
			}
			boomEnabled = false
			m.ime.pendingActivate = true
			m.meta.modalFlags |= winModalPendingParentHide
			// Direct OS Closed() callback (bypassing Window.Close and CloseRequested).
			fws["M"].h.Closed()
			if !m.closed || m.ime.pendingActivate || m.meta.modalFlags&winModalPendingParentHide != 0 ||
				a.modal.safepointConsecPanics != 0 {
				t.Fatalf("direct handleClosed did not clear flags/reset breaker: closed=%v pendAct=%v flags=%v consec=%d",
					m.closed, m.ime.pendingActivate, m.meta.modalFlags, a.modal.safepointConsecPanics)
			}
			plat.drainPosts()
			if p.platModalBlockScope() != platform.ModalBlockNone || p.isModalBlocked() || a.modal.syncDirty() || a.modal.reconcileDirty() {
				t.Fatalf("safepoint after direct handleClosed did not heal P: scope=%v blocked=%v sync=%v rec=%v",
					p.platModalBlockScope(), p.isModalBlocked(), a.modal.syncDirty(), a.modal.reconcileDirty())
			}
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform(direct handleClosed breaker reset): %v", err)
		}
	})
}
