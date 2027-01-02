package core

import (
	"context"
	"errors"
	"slices"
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
