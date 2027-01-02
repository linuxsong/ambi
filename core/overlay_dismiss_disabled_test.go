package core

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestOverlayDismissOnDisabledValidationAndSnapshot(t *testing.T) {
	t.Parallel()

	noopDismiss := func(*Cx) {}
	base := snapshotOverlaySpec(OverlaySpec{OnDismiss: noopDismiss})
	withDisabled := snapshotOverlaySpec(OverlaySpec{DismissOnDisabled: true, OnDismiss: noopDismiss})
	if base.dismissOnDisabled || !withDisabled.dismissOnDisabled {
		t.Fatalf("snapshot dismissOnDisabled mismatch: base=%v with=%v", base.dismissOnDisabled, withDisabled.dismissOnDisabled)
	}
	if overlaySpecEqual(base, withDisabled) {
		t.Fatal("DismissOnDisabled must affect overlaySpecEqual")
	}

	rejectTests := []struct {
		name       string
		spec       OverlaySpec
		wantErr    error
		wantCode   overlayRejectCode
		wantDetail uint64
	}{
		{
			name:       "missing onDismiss",
			spec:       OverlaySpec{DismissOnDisabled: true},
			wantErr:    errOverlayMissingOnDismiss,
			wantCode:   ovRejectMissingOnDismiss,
			wantDetail: 1 << 4,
		},
		{
			name:       "missing onDismiss with hidden",
			spec:       OverlaySpec{DismissOnHidden: true, DismissOnDisabled: true},
			wantErr:    errOverlayMissingOnDismiss,
			wantCode:   ovRejectMissingOnDismiss,
			wantDetail: (1 << 3) | (1 << 4),
		},
		{
			name:     "modal conflict with onDismiss",
			spec:     OverlaySpec{Modal: true, DismissOnDisabled: true, OnDismiss: noopDismiss},
			wantErr:  errOverlayDismissOnDisabledModalConflict,
			wantCode: ovRejectDismissOnDisabledModalConflict,
		},
		{
			name:     "modal conflict without onDismiss",
			spec:     OverlaySpec{Modal: true, DismissOnDisabled: true},
			wantErr:  errOverlayDismissOnDisabledModalConflict,
			wantCode: ovRejectDismissOnDisabledModalConflict,
		},
	}
	for _, tc := range rejectTests {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			t.Parallel()
			sig, err := validateOverlaySpec(snapshotOverlaySpec(tc.spec))
			if !errors.Is(err, tc.wantErr) || sig.code != tc.wantCode || sig.detail != tc.wantDetail {
				t.Fatalf("validate = (%+v, %v), want code=%d detail=%d err=%v", sig, err, tc.wantCode, tc.wantDetail, tc.wantErr)
			}
			spec := tc.spec
			spec.Content = func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) }
			hc := newCorePre2BHeadless(t, nil, Overlay(spec))
			defer hc.Close()
			if len(hc.Errors()) != 1 || !errors.Is(hc.Errors()[0], tc.wantErr) {
				t.Fatalf("Phase 3c errors = %v, want %v", hc.Errors(), tc.wantErr)
			}
			if len(hc.win.pipeline.tree.overlays) != 0 || len(hc.win.pipeline.tree.overlayPlacedOrder) != 0 {
				t.Fatal("rejected overlay must not activate")
			}
		})
	}

	validCombos := []struct {
		name  string
		build func(onDismiss func(*Cx)) OverlaySpec
	}{
		{
			name: "top layer",
			build: func(onDismiss func(*Cx)) OverlaySpec {
				return OverlaySpec{
					Position:          &Point{X: 20, Y: 20},
					Layer:             OverlayLayerTop,
					DismissOnDisabled: true,
					OnDismiss:         onDismiss,
				}
			},
		},
		{
			name: "preserve focus",
			build: func(onDismiss func(*Cx)) OverlaySpec {
				return OverlaySpec{
					Position:          &Point{X: 20, Y: 20},
					PreserveFocus:     true,
					DismissOnDisabled: true,
					OnDismiss:         onDismiss,
				}
			},
		},
		{
			name: "pass through",
			build: func(onDismiss func(*Cx)) OverlaySpec {
				return OverlaySpec{
					Position:          &Point{X: 20, Y: 20},
					PassThrough:       true,
					DismissOnDisabled: true,
					OnDismiss:         onDismiss,
				}
			},
		},
	}
	for _, tc := range validCombos {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			disabled := NewState(false)
			open := NewState(true)
			dismissed := 0
			hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
				spec := tc.build(func(*Cx) {
					dismissed++
					open.Set(false)
				})
				if open.Get(cx) {
					spec.Content = func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(24).Build()) }
				}
				return Div(Overlay(spec)).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
			}))
			defer hc.Close()

			if len(hc.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", hc.Errors())
			}
			if len(hc.win.pipeline.tree.overlays) != 1 {
				t.Fatalf("initial active overlays = %d, want 1", len(hc.win.pipeline.tree.overlays))
			}

			disabled.Set(true)
			hc.Settle()
			if dismissed != 1 {
				t.Fatalf("dismissed = %d, want 1", dismissed)
			}
			if len(hc.win.pipeline.tree.overlays) != 0 {
				t.Fatalf("active overlays after disable = %d, want 0", len(hc.win.pipeline.tree.overlays))
			}
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("VerifyIncremental: %v", err)
			}
		})
	}
}

func TestOverlayDismissOnDisabledBasicCompatAndRevive(t *testing.T) {
	t.Parallel()

	t.Run("same_frame_deactivation_single_callback_and_no_double_fire_with_interactive", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		open := NewState(true)
		dismissed := 0
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			var content func(*Cx) Element
			if open.Get(cx) {
				content = func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(30).Build()) }
			}
			return Column(
				Div(
					Overlay(OverlaySpec{
						Position:              &Point{X: 20, Y: 20},
						DismissOnOutsideClick: true,
						DismissOnDisabled:     true,
						OnDismiss: func(*Cx) {
							dismissed++
							open.Set(false)
						},
						Content: content,
					}),
				).Disabled(disabled.Get(cx)).Style(NewStyle().Width(80).Height(40).Build()),
			)
		}))
		defer hc.Close()

		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("initial overlays = %d, want 1", len(hc.win.pipeline.tree.overlays))
		}
		// Hold post-event drain window open to assert same-frame deactivation
		// occurs before phaseDraining invokes OnDismiss.
		hc.win.input.dispatchDepth++
		disabled.Set(true)
		hc.Frame()
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("overlays after disabled frame = %d, want 0 (same-frame deactivation)", len(hc.win.pipeline.tree.overlays))
		}
		if dismissed != 0 {
			t.Fatalf("OnDismiss fired before phaseDraining: %d", dismissed)
		}
		hc.win.input.dispatchDepth--
		hc.Settle()
		if dismissed != 1 {
			t.Fatalf("OnDismiss count = %d, want 1", dismissed)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}

		// Re-enable and re-open, then trigger interactive outside-click dismiss
		// whose callback disables the ancestor in the same turn: must fire only once.
		disabled.Set(false)
		open.Set(true)
		dismissed = 0
		hc.Settle()
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("reopened overlays = %d, want 1", len(hc.win.pipeline.tree.overlays))
		}

		hc2Dismissed := 0
		hc2Disabled := NewState(false)
		hc2 := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:              &Point{X: 20, Y: 20},
					DismissOnOutsideClick: true,
					DismissOnDisabled:     true,
					OnDismiss: func(*Cx) {
						hc2Dismissed++
						hc2Disabled.Set(true)
					},
					Content: func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(30).Build()) },
				}),
			).Disabled(hc2Disabled.Get(cx)).Style(NewStyle().Width(80).Height(40).Build())
		}))
		defer hc2.Close()

		corePre2BClick(hc2, Point{X: 350, Y: 250})
		hc2.Settle()
		if hc2Dismissed != 1 {
			t.Fatalf("interactive + same-turn disable fired OnDismiss %d times, want 1", hc2Dismissed)
		}
		if len(hc2.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("overlay active after disable = %d, want 0", len(hc2.win.pipeline.tree.overlays))
		}
		if err := hc2.VerifyIncremental(); err != nil {
			t.Fatalf("hc2 VerifyIncremental: %v", err)
		}
	})

	t.Run("dismiss_on_disabled_false_stays_active_compat", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		dismissed := 0
		childRef := NewRef()
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 20, Y: 20},
					DismissOnDisabled: false,
					OnDismiss:         func(*Cx) { dismissed++ },
					Content: func(*Cx) Element {
						return Div().Ref(childRef).Style(NewStyle().Width(50).Height(30).Build())
					},
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(80).Height(40).Build())
		}))
		defer hc.Close()

		disabled.Set(true)
		hc.Settle()
		if dismissed != 0 {
			t.Fatalf("DismissOnDisabled=false called OnDismiss %d times, want 0", dismissed)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("DismissOnDisabled=false deactivated overlay: count=%d, want 1", len(hc.win.pipeline.tree.overlays))
		}
		childNode := hc.win.pipeline.tree.arena.resolve(childRef.NodeID())
		if childNode == nil || childNode.flags&flagDisabled == 0 {
			t.Fatal("overlay content must still inherit flagDisabled when DismissOnDisabled=false")
		}
		disabled.Set(false)
		hc.Settle()
		if childNode := hc.win.pipeline.tree.arena.resolve(childRef.NodeID()); childNode == nil || childNode.flags&flagDisabled != 0 {
			t.Fatal("overlay content must clear flagDisabled when ancestor re-enables")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("refused_dismiss_does_not_spin_and_revives_on_reenable_or_flag_off", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		dismissOnDisabled := NewState(true)
		dismissed := 0
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 20, Y: 20},
					DismissOnDisabled: dismissOnDisabled.Get(cx),
					OnDismiss: func(*Cx) {
						// Intentionally refuse to clear Content.
						dismissed++
					},
					Content: func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(30).Build()) },
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(80).Height(40).Build())
		}))
		defer hc.Close()

		disabled.Set(true)
		hc.Settle()
		if dismissed != 1 {
			t.Fatalf("refused dismiss count = %d, want 1", dismissed)
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("refused overlay must remain inactive while disabled, got %d", len(hc.win.pipeline.tree.overlays))
		}
		if hc.win.pipeline.hasUnsettledFrameWork() || hc.win.pipeline.lifecycle.hasPostEvents() {
			t.Fatal("refused overlay must not keep unsettled frame work while disabled")
		}
		// Extra steady-state frame must not re-fire OnDismiss or activate.
		hc.Frame()
		if dismissed != 1 || len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("steady disabled frame drifted: dismissed=%d active=%d", dismissed, len(hc.win.pipeline.tree.overlays))
		}

		// Re-enabling the ancestor revives the overlay automatically.
		disabled.Set(false)
		hc.Settle()
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("overlay must revive on ancestor re-enable, got active=%d", len(hc.win.pipeline.tree.overlays))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after re-enable: %v", err)
		}

		// Disabling again dismisses once more; switching DismissOnDisabled to false revives while still disabled.
		disabled.Set(true)
		hc.Settle()
		if dismissed != 2 || len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("second disable cycle mismatch: dismissed=%d active=%d", dismissed, len(hc.win.pipeline.tree.overlays))
		}
		dismissOnDisabled.Set(false)
		hc.Settle()
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("overlay must revive when DismissOnDisabled flips false, got active=%d", len(hc.win.pipeline.tree.overlays))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after flag toggle: %v", err)
		}
	})
}

func TestOverlayDismissOnDisabledFastPathFallbackAndStyleTransition(t *testing.T) {
	t.Parallel()

	// Verify both canRunOverlayFastPath and runOverlayFastPath refuse to keep an
	// overlay active once host acquires flagDisabled with DismissOnDisabled=true,
	// and verify resolveOverlayHostStyle transitions (Disabled false->true->false)
	// without rebuilding the overlay component itself.
	disabled := NewState(false)
	dismissed := 0
	var ovNodeID NodeID
	innerOverlay := Func(func(*Cx) Element {
		return Overlay(OverlaySpec{
			Position:          &Point{X: 30, Y: 30},
			DismissOnDisabled: true,
			OnDismiss:         func(*Cx) { dismissed++ },
			Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(30).Build()) },
		})
	})
	hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
		return Div(innerOverlay).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
	}))
	defer hc.Close()

	if len(hc.win.pipeline.tree.overlays) != 1 {
		t.Fatalf("initial active overlays = %d, want 1", len(hc.win.pipeline.tree.overlays))
	}
	ovNodeID = hc.win.pipeline.tree.overlays[0]
	ovNode := hc.win.pipeline.tree.arena.resolve(ovNodeID)
	if ovNode == nil {
		t.Fatal("overlay host node not found")
	}

	// Directly verify fast-path guard predicates when flagDisabled appears on an active overlay.
	ctx := &overlayRunCtx{baseTheme: LightTheme(), width: 400, height: 300, scale: 1}
	st := &presentRestartState{}
	ovNode.flags |= flagDisabled
	if hc.win.pipeline.canRunOverlayFastPath(hc.win.pipeline.tree.rootNode(), ctx, st) {
		t.Fatal("canRunOverlayFastPath must return false when DismissOnDisabled overlay host has flagDisabled")
	}
	if done, _, _ := hc.win.pipeline.runOverlayFastPath(hc.win.pipeline.tree.rootNode(), ctx, st); done {
		t.Fatal("runOverlayFastPath must abort to slow path when DismissOnDisabled overlay host has flagDisabled")
	}
	ovNode.flags &^= flagDisabled

	// Real pipeline transition: ancestor Disabled(false -> true -> false) via style propagation.
	disabled.Set(true)
	hc.Settle()
	if dismissed != 1 || len(hc.win.pipeline.tree.overlays) != 0 {
		t.Fatalf("after ancestor disable: dismissed=%d active=%d, want 1/0", dismissed, len(hc.win.pipeline.tree.overlays))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after disable: %v", err)
	}

	disabled.Set(false)
	hc.Settle()
	if len(hc.win.pipeline.tree.overlays) != 1 {
		t.Fatalf("after ancestor re-enable: active=%d, want 1", len(hc.win.pipeline.tree.overlays))
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after re-enable: %v", err)
	}
}

func TestOverlayDismissOnDisabledNestedAndModalBarrier(t *testing.T) {
	t.Parallel()

	t.Run("parent_and_child_nonmodal_lifo_single_call", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		var order []string
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnDisabled: true,
					OnDismiss:         func(*Cx) { order = append(order, "parent") },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:          &Point{X: 40, Y: 40},
								DismissOnDisabled: true,
								OnDismiss:         func(*Cx) { order = append(order, "child") },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Style(NewStyle().Width(80).Height(50).Build())
					},
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
		}))
		defer hc.Close()

		if len(hc.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("initial active overlays = %d, want 2", len(hc.win.pipeline.tree.overlays))
		}
		disabled.Set(true)
		hc.Settle()
		if !slices.Equal(order, []string{"child", "parent"}) {
			t.Fatalf("nested dismiss order = %v, want [child parent]", order)
		}
		if len(hc.win.pipeline.tree.overlays) != 0 {
			t.Fatalf("active overlays = %d, want 0", len(hc.win.pipeline.tree.overlays))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("modal_barrier_blocks_byDisabled_but_allows_byHidden", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		hidden := NewState(false)
		var order []string
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnHidden:   true,
					DismissOnDisabled: true,
					OnDismiss:         func(*Cx) { order = append(order, "parent") },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:        &Point{X: 40, Y: 40},
								Modal:           true,
								DismissOnHidden: true,
								OnDismiss:       func(*Cx) { order = append(order, "modal") },
								Content: func(*Cx) Element {
									return Div(
										Overlay(OverlaySpec{
											Position:          &Point{X: 70, Y: 70},
											DismissOnHidden:   true,
											DismissOnDisabled: true,
											OnDismiss:         func(*Cx) { order = append(order, "grandchild") },
											Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
										}),
									).Style(NewStyle().Width(80).Height(50).Build())
								},
							}),
						).Style(NewStyle().Width(100).Height(60).Build())
					},
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(120).Height(80).Hidden(hidden.Get(cx)).Build())
		}))
		defer hc.Close()

		if len(hc.win.pipeline.tree.overlays) != 3 {
			t.Fatalf("initial active overlays = %d, want 3", len(hc.win.pipeline.tree.overlays))
		}

		// Case A: ancestor Disabled must stop at the nested Modal barrier.
		disabled.Set(true)
		hc.Settle()
		if !slices.Equal(order, []string{"parent"}) {
			t.Fatalf("disabled nested modal barrier order = %v, want [parent]", order)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after disabled: %v", err)
		}

		// Re-enable so all 3 overlays revive, then test ancestor Hidden:
		// byHidden must penetrate the Modal barrier to both modal and grandchild.
		order = nil
		disabled.Set(false)
		hc.Settle()
		if len(hc.win.pipeline.tree.overlays) != 3 {
			t.Fatalf("revived active overlays = %d, want 3", len(hc.win.pipeline.tree.overlays))
		}

		hidden.Set(true)
		hc.Settle()
		if !slices.Equal(order, []string{"grandchild", "modal", "parent"}) {
			t.Fatalf("hidden nested modal order = %v, want [grandchild modal parent]", order)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after hidden: %v", err)
		}
	})

	t.Run("parent_false_child_true_dismisses_child_only", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		parentHits, childHits := 0, 0
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnDisabled: false,
					OnDismiss:         func(*Cx) { parentHits++ },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:          &Point{X: 40, Y: 40},
								DismissOnDisabled: true,
								OnDismiss:         func(*Cx) { childHits++ },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Style(NewStyle().Width(80).Height(50).Build())
					},
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
		}))
		defer hc.Close()

		disabled.Set(true)
		hc.Settle()
		if parentHits != 0 || childHits != 1 {
			t.Fatalf("parent/child dismiss counts = %d/%d, want 0/1", parentHits, childHits)
		}
		if len(hc.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("remaining active overlays = %d, want 1 (parent only)", len(hc.win.pipeline.tree.overlays))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("reenable_before_drain_invalidates_stale_nested_ticket", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		parentHits, childHits := 0, 0
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnDisabled: true,
					OnDismiss:         func(*Cx) { parentHits++ },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:          &Point{X: 40, Y: 40},
								DismissOnDisabled: true,
								OnDismiss:         func(*Cx) { childHits++ },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Style(NewStyle().Width(80).Height(50).Build())
					},
				}),
			).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
		}))
		defer hc.Close()

		hc.win.input.dispatchDepth++
		disabled.Set(true)
		hc.Frame()
		disabled.Set(false)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if childHits != 0 || parentHits != 1 {
			t.Fatalf("frozen re-enable hits: child=%d parent=%d, want 0/1", childHits, parentHits)
		}
		if len(hc.win.pipeline.tree.overlays) != 2 {
			t.Fatalf("revived overlays = %d, want 2", len(hc.win.pipeline.tree.overlays))
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("frame1_disable_child_frame2_disable_parent_transfers_inactive_child_dismiss", func(t *testing.T) {
		t.Parallel()
		parentDisabled := NewState(false)
		childDisabled := NewState(false)
		var order []string
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnDisabled: true,
					OnDismiss:         func(*Cx) { order = append(order, "parent") },
					Content: func(cx *Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:          &Point{X: 40, Y: 40},
								DismissOnDisabled: true,
								OnDismiss:         func(*Cx) { order = append(order, "child") },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Disabled(childDisabled.Get(cx)).Style(NewStyle().Width(80).Height(50).Build())
					},
				}),
			).Disabled(parentDisabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
		}))
		defer hc.Close()

		hc.win.input.dispatchDepth++
		childDisabled.Set(true)
		hc.Frame()
		parentDisabled.Set(true)
		hc.Frame()
		hc.win.input.dispatchDepth--
		hc.Settle()

		if !slices.Equal(order, []string{"child", "parent"}) {
			t.Fatalf("transferred inactive child dismiss order = %v, want [child parent]", order)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestOverlayDismissOnDisabledFocusRestoreSkipsDisabledTrigger(t *testing.T) {
	t.Parallel()

	t.Run("trigger_ref_disabled_falls_back_to_enabled_neighbor", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		open := NewState(true)
		neighborRef := NewRef()
		triggerRef := NewRef()
		ovBtnRef := NewRef()
		dismissed := 0

		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			var ovContent func(*Cx) Element
			if open.Get(cx) {
				ovContent = func(*Cx) Element {
					return Div().Ref(ovBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(28).Build())
				}
			}
			return Column(
				Div().Ref(neighborRef).Focusable(true).Style(NewStyle().Width(80).Height(28).Build()),
				Div(
					Div().Ref(triggerRef).Focusable(true).Style(NewStyle().Width(80).Height(28).Build()),
					Overlay(OverlaySpec{
						AnchorRef:         triggerRef,
						TriggerRef:        triggerRef,
						FocusOnOpen:       true,
						RestoreFocus:      true,
						DismissOnDisabled: true,
						OnDismiss: func(*Cx) {
							dismissed++
							open.Set(false)
						},
						Content: ovContent,
					}),
				).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(40).Build()),
			)
		}))
		defer hc.Close()

		if got := hc.FocusedNode(); got != uint64(ovBtnRef.NodeID()) {
			t.Fatalf("initial focus = %d, want overlay button %d", got, ovBtnRef.NodeID())
		}

		disabled.Set(true)
		hc.Settle()

		if dismissed != 1 {
			t.Fatalf("dismissed = %d, want 1", dismissed)
		}
		if got := hc.FocusedNode(); got == uint64(triggerRef.NodeID()) || got != uint64(neighborRef.NodeID()) {
			t.Fatalf("focus after disabling trigger subtree = %d, want enabled neighbor %d (trigger=%d)",
				got, neighborRef.NodeID(), triggerRef.NodeID())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("trigger_node_disabled_with_no_enabled_neighbor_clears_focus", func(t *testing.T) {
		t.Parallel()
		disabled := NewState(false)
		open := NewState(false)
		triggerRef := NewRef()
		ovBtnRef := NewRef()
		dismissed := 0

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                320,
			Height:               200,
			Scale:                1,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ov Element
				if open.Get(cx) {
					ov = Overlay(OverlaySpec{
						Position:          &Point{X: 20, Y: 60},
						TriggerNode:       triggerRef.NodeID(),
						FocusOnOpen:       true,
						RestoreFocus:      true,
						DismissOnDisabled: true,
						OnDismiss: func(*Cx) {
							dismissed++
							open.Set(false)
						},
						Content: func(*Cx) Element {
							return Div().Ref(ovBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(28).Build())
						},
					})
				}
				return Div(
					Div().Ref(triggerRef).Focusable(true).Style(NewStyle().Width(80).Height(28).Build()),
					ov,
				).Disabled(disabled.Get(cx)).Style(NewStyle().Width(100).Height(40).Build())
			}),
		})
		defer hc.Close()

		hc.Focus(uint64(triggerRef.NodeID()))
		hc.Settle()
		if got := hc.FocusedNode(); got != uint64(triggerRef.NodeID()) {
			t.Fatalf("focus before open = %d, want trigger %d", got, triggerRef.NodeID())
		}
		open.Set(true)
		hc.Settle()
		if got := hc.FocusedNode(); got != uint64(ovBtnRef.NodeID()) {
			t.Fatalf("focus on open = %d, want overlay button %d", got, ovBtnRef.NodeID())
		}

		disabled.Set(true)
		hc.Settle()
		if dismissed != 1 {
			t.Fatalf("dismissed = %d, want 1", dismissed)
		}
		if got := hc.FocusedNode(); got != 0 {
			t.Fatalf("focus when no enabled neighbor exists = %d, want 0", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})
}

func TestOverlayNestedCollectMergesIntermediateNodeFlags(t *testing.T) {
	t.Parallel()

	t.Run("ordinary_ancestor_hidden_merges_and_dismisses_nested_child", func(t *testing.T) {
		t.Parallel()
		// Part A: end-to-end ordinary ancestor container Hidden(true) closes nested child overlay.
		ancHidden := NewState(false)
		var e2eOrder []string
		hcE2E := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Div(
					Overlay(OverlaySpec{
						Position:        &Point{X: 10, Y: 10},
						DismissOnHidden: true,
						OnDismiss:       func(*Cx) { e2eOrder = append(e2eOrder, "parent") },
						Content: func(*Cx) Element {
							return Div(
								Overlay(OverlaySpec{
									Position:        &Point{X: 40, Y: 40},
									DismissOnHidden: true,
									OnDismiss:       func(*Cx) { e2eOrder = append(e2eOrder, "child") },
									Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
								}),
							).Style(NewStyle().Width(80).Height(50).Build())
						},
					}),
				).Style(NewStyle().Width(90).Height(60).Build()),
			).Style(NewStyle().Width(100).Height(70).Hidden(ancHidden.Get(cx)).Build())
		}))
		defer hcE2E.Close()

		ancHidden.Set(true)
		hcE2E.Settle()
		if !slices.Equal(e2eOrder, []string{"child", "parent"}) {
			t.Fatalf("ordinary ancestor hidden order = %v, want [child parent]", e2eOrder)
		}
		if err := hcE2E.VerifyIncremental(); err != nil {
			t.Fatalf("hcE2E VerifyIncremental: %v", err)
		}

		// Part B: intermediate non-overlay node carries flagHidden while parent deactivates
		// only due to flagDisabled (byHidden=false). Merging n.flags&flagHidden must dismiss
		// the nested DismissOnHidden-only child before parent.
		parentDisabled := NewState(false)
		midRef := NewRef()
		var order []string
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:          &Point{X: 10, Y: 10},
					DismissOnDisabled: true,
					OnDismiss:         func(*Cx) { order = append(order, "parent") },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:        &Point{X: 40, Y: 40},
								DismissOnHidden: true,
								OnDismiss:       func(*Cx) { order = append(order, "child") },
								Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Ref(midRef).Style(NewStyle().Width(80).Height(50).Build())
					},
				}),
			).Disabled(parentDisabled.Get(cx)).Style(NewStyle().Width(100).Height(60).Build())
		}))
		defer hc.Close()

		midNode := hc.win.pipeline.tree.arena.resolve(midRef.NodeID())
		if midNode == nil {
			t.Fatal("intermediate container node not found")
		}
		midNode.flags |= flagHidden
		parentDisabled.Set(true)
		hc.Settle()

		if !slices.Equal(order, []string{"child", "parent"}) {
			t.Fatalf("intermediate flagHidden merge order = %v, want [child parent]", order)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("ordinary_ancestor_disabled_merges_and_respects_opt_in", func(t *testing.T) {
		t.Parallel()
		// Part A: end-to-end ordinary ancestor container Disabled(true) closes opt-in child
		// overlay while keeping DismissOnDisabled=false sibling open.
		ancDisabled := NewState(false)
		optInHits, optOutHits := 0, 0
		hcE2E := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Div(
					Overlay(OverlaySpec{
						Position:          &Point{X: 10, Y: 10},
						DismissOnDisabled: true,
						OnDismiss:         func(*Cx) { optInHits++ },
						Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
					Overlay(OverlaySpec{
						Position:          &Point{X: 60, Y: 10},
						DismissOnDisabled: false,
						OnDismiss:         func(*Cx) { optOutHits++ },
						Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
					}),
				).Style(NewStyle().Width(100).Height(50).Build()),
			).Disabled(ancDisabled.Get(cx)).Style(NewStyle().Width(120).Height(60).Build())
		}))
		defer hcE2E.Close()

		ancDisabled.Set(true)
		hcE2E.Settle()
		if optInHits != 1 || optOutHits != 0 || len(hcE2E.win.pipeline.tree.overlays) != 1 {
			t.Fatalf("ordinary ancestor disabled mismatch: optIn=%d optOut=%d active=%d, want 1/0/1",
				optInHits, optOutHits, len(hcE2E.win.pipeline.tree.overlays))
		}
		if err := hcE2E.VerifyIncremental(); err != nil {
			t.Fatalf("hcE2E VerifyIncremental: %v", err)
		}

		// Part B: intermediate non-overlay node carries flagDisabled while parent deactivates
		// only due to flagHidden (byDisabled=false). Merging n.flags&flagDisabled must dismiss
		// the opt-in child while leaving the DismissOnDisabled=false sibling untouched.
		parentHidden := NewState(false)
		midRef := NewRef()
		var order []string
		optOutNestedHits := 0
		hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Position:        &Point{X: 10, Y: 10},
					DismissOnHidden: true,
					OnDismiss:       func(*Cx) { order = append(order, "parent") },
					Content: func(*Cx) Element {
						return Div(
							Overlay(OverlaySpec{
								Position:          &Point{X: 40, Y: 40},
								DismissOnDisabled: true,
								OnDismiss:         func(*Cx) { order = append(order, "child-optin") },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
							Overlay(OverlaySpec{
								Position:          &Point{X: 80, Y: 40},
								DismissOnDisabled: false,
								OnDismiss:         func(*Cx) { optOutNestedHits++ },
								Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
							}),
						).Ref(midRef).Style(NewStyle().Width(120).Height(60).Build())
					},
				}),
			).Style(NewStyle().Width(140).Height(80).Hidden(parentHidden.Get(cx)).Build())
		}))
		defer hc.Close()

		midNode := hc.win.pipeline.tree.arena.resolve(midRef.NodeID())
		if midNode == nil {
			t.Fatal("intermediate container node not found")
		}
		midNode.flags |= flagDisabled
		parentHidden.Set(true)
		hc.Settle()

		if !slices.Equal(order, []string{"child-optin", "parent"}) || optOutNestedHits != 0 {
			t.Fatalf("intermediate flagDisabled merge mismatch: order=%v optOut=%d, want [child-optin parent] / 0",
				order, optOutNestedHits)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("modal_subtree_intermediate_container_disabled_and_hidden_dismiss_nested_children", func(t *testing.T) {
		t.Parallel()
		// Part A: end-to-end intermediate container inside an active Modal sets Disabled(true)
		// or Hidden(true), dismissing nested child overlays according to their opt-in flags.
		midDisabled := NewState(false)
		midHidden := NewState(false)
		disHits, hidHits, optOutHits := 0, 0, 0
		hcE2E := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
			return Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Modal:    true,
				Content: func(ocx *Cx) Element {
					return Div(
						Overlay(OverlaySpec{
							Position:          &Point{X: 30, Y: 30},
							DismissOnDisabled: true,
							OnDismiss:         func(*Cx) { disHits++ },
							Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
						}),
						Overlay(OverlaySpec{
							Position:        &Point{X: 70, Y: 30},
							DismissOnHidden: true,
							OnDismiss:       func(*Cx) { hidHits++ },
							Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
						}),
						Overlay(OverlaySpec{
							Position:          &Point{X: 110, Y: 30},
							DismissOnDisabled: false,
							OnDismiss:         func(*Cx) { optOutHits++ },
							Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
						}),
					).Disabled(midDisabled.Get(ocx)).Style(NewStyle().Width(160).Height(80).Hidden(midHidden.Get(ocx)).Build())
				},
			})
		}))
		defer hcE2E.Close()

		midDisabled.Set(true)
		hcE2E.Settle()
		if disHits != 1 || hidHits != 0 || optOutHits != 0 {
			t.Fatalf("modal inner disabled hits: dis=%d hid=%d optOut=%d, want 1/0/0", disHits, hidHits, optOutHits)
		}
		if err := hcE2E.VerifyIncremental(); err != nil {
			t.Fatalf("hcE2E VerifyIncremental after midDisabled: %v", err)
		}

		midDisabled.Set(false)
		hcE2E.Settle()
		midHidden.Set(true)
		hcE2E.Settle()
		if disHits != 1 || hidHits != 1 || optOutHits != 0 {
			t.Fatalf("modal inner hidden hits: dis=%d hid=%d optOut=%d, want 1/1/0", disHits, hidHits, optOutHits)
		}
		if err := hcE2E.VerifyIncremental(); err != nil {
			t.Fatalf("hcE2E VerifyIncremental after midHidden: %v", err)
		}

		// Part B: nested Modal barrier clears outer byDisabled=true to false, then an
		// intermediate container inside the Modal carries its own flagDisabled or flagHidden
		// during parent deactivation. collectNestedHiddenDismissals must re-enable
		// nextDisabled / nextHidden from the modal-interior node flags.
		for _, tc := range []struct {
			name      string
			flag      nodeFlags
			wantOrder []string
		}{
			{name: "modal_inner_flagDisabled", flag: flagDisabled, wantOrder: []string{"gc-disabled", "parent"}},
			{name: "modal_inner_flagHidden", flag: flagHidden, wantOrder: []string{"gc-hidden", "parent"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				parentDisabled := NewState(false)
				modalMidRef := NewRef()
				var order []string
				hc := newCorePre2BHeadless(t, nil, Func(func(cx *Cx) Element {
					return Div(
						Overlay(OverlaySpec{
							Position:          &Point{X: 10, Y: 10},
							DismissOnDisabled: true,
							OnDismiss:         func(*Cx) { order = append(order, "parent") },
							Content: func(*Cx) Element {
								return Div(
									Overlay(OverlaySpec{
										Position:        &Point{X: 30, Y: 30},
										Modal:           true,
										DismissOnHidden: true,
										OnDismiss:       func(*Cx) { order = append(order, "modal") },
										Content: func(*Cx) Element {
											return Div(
												Overlay(OverlaySpec{
													Position:          &Point{X: 50, Y: 50},
													DismissOnDisabled: true,
													OnDismiss:         func(*Cx) { order = append(order, "gc-disabled") },
													Content:           func(*Cx) Element { return Div().Style(NewStyle().Width(24).Height(18).Build()) },
												}),
												Overlay(OverlaySpec{
													Position:        &Point{X: 90, Y: 50},
													DismissOnHidden: true,
													OnDismiss:       func(*Cx) { order = append(order, "gc-hidden") },
													Content:         func(*Cx) Element { return Div().Style(NewStyle().Width(24).Height(18).Build()) },
												}),
											).Ref(modalMidRef).Style(NewStyle().Width(140).Height(70).Build())
										},
									}),
								).Style(NewStyle().Width(160).Height(90).Build())
							},
						}),
					).Disabled(parentDisabled.Get(cx)).Style(NewStyle().Width(180).Height(100).Build())
				}))
				defer hc.Close()

				if len(hc.win.pipeline.tree.overlays) != 4 {
					t.Fatalf("initial active overlays = %d, want 4", len(hc.win.pipeline.tree.overlays))
				}
				modalMidNode := hc.win.pipeline.tree.arena.resolve(modalMidRef.NodeID())
				if modalMidNode == nil {
					t.Fatal("modal intermediate container node not found")
				}
				modalMidNode.flags |= tc.flag
				parentDisabled.Set(true)
				hc.Settle()

				if !slices.Equal(order, tc.wantOrder) {
					t.Fatalf("%s order = %v, want %v", tc.name, order, tc.wantOrder)
				}
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s VerifyIncremental: %v", tc.name, err)
				}
			})
		}
	})
}
