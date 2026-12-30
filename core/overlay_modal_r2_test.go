package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestModalFaultPurgedHostPenetratesNonModalNestedOverlay(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("match_purged_fault_host_penetrates_non_modal_nested_overlay", func(t *testing.T) {
		t.Parallel()
		// M1 (fault modal) -> P1 (healthy non-modal overlay) -> BN_inner (fails, unmounts rDeep).
		// hostOverlayID points to P1 (alive, !ownFault), so matchPurgedFaultHost must walk up to M1!
		rDeep := NewRef()
		crashInner := NewState(false)
		p1Pt := Point{X: 20, Y: 20}
		m2Pt := Point{X: 180, Y: 20}
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Overlay(OverlaySpec{
					Modal: true,
					Scrim: true,
					Content: func(*Cx) Element {
						return Column(
							ErrorBoundary(
								func(*Cx) Element { panic("m1-own-fault") },
								func(error, func()) Element { return Div().Style(plain).ID("m1-own-fb") },
							),
							Overlay(OverlaySpec{
								Position: &p1Pt,
								Content: func(*Cx) Element {
									return ErrorBoundary(
										func(cx *Cx) Element {
											if crashInner.Get(cx) {
												panic("p1-inner-bn-boom")
											}
											return Div().Ref(rDeep).Style(plain)
										},
										func(error, func()) Element { return Div().Style(plain) },
									)
								},
							}),
						)
					},
				}),
				Overlay(OverlaySpec{
					Modal:      true,
					TriggerRef: rDeep,
					Position:   &m2Pt,
					Content:    func(*Cx) Element { return Div().Style(plain).ID("m2-penetrate") },
				}),
			),
		})
		assertNoVerifyErr(t, hc)
		crashInner.Set(true)
		hc.Frame()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		tree := hc.win.pipeline.tree
		m1Info, err := hc.Inspect("m1-own-fb")
		if err != nil {
			t.Fatal(err)
		}
		m1Host := enclosingOverlay(tree.arena.resolve(NodeID(m1Info.NodeID)))
		m2Info, err := hc.Inspect("m2-penetrate")
		if err != nil {
			t.Fatal(err)
		}
		m2Host := enclosingOverlay(tree.arena.resolve(NodeID(m2Info.NodeID)))
		if tree.activeModalID != m1Host.id || !m1Host.overlayCold().faultActive ||
			m2Host.overlayCold().isIndependentModal() || m2Host.overlayCold().ownerModalID != m1Host.id {
			t.Fatalf("matchPurgedFaultHost must penetrate non-modal P1 to M1 %d: active=%d m2=(indep=%v owner=%d)",
				m1Host.id, tree.activeModalID, m2Host.overlayCold().isIndependentModal(), m2Host.overlayCold().ownerModalID)
		}
	})
}

func TestModalFaultTopologyARetryAndDeactivateClear(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()

	t.Run("zero_frame_retry_before_escape_enters_retrying_and_stays_open", func(t *testing.T) {
		t.Parallel()
		broken := NewState(true)
		var retryFn func()
		hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
			Width:  320,
			Height: 240,
			Root: Overlay(OverlaySpec{
				Modal: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(cx *Cx) Element {
							if broken.Get(cx) {
								panic("zero-frame-boom")
							}
							return Div().Style(plain).ID("zero-frame-healed")
						},
						func(_ error, retry func()) Element {
							if retryFn == nil {
								retryFn = retry
							}
							return Div().Style(plain)
						},
					)
				},
			}),
		})
		assertNoVerifyErr(t, hc)
		ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
		// Call retry() BEFORE Escape in the same unflushed turn!
		broken.Set(false)
		retryFn()
		dispatchUnflushedKey(hc.win, KeyEvent{Key: KeyEscape})
		if ovNode.overlayCold().faultDismiss != faultDismissRetrying {
			t.Fatalf("dismissFaultModal after zero-frame retry must set faultDismissRetrying, got %d", ovNode.overlayCold().faultDismiss)
		}
		// Exercise resolveSingleOverlayLogicalWork for faultDismissRetrying too.
		if !resolveSingleOverlayLogicalWork(hc.win.pipeline.tree, ovNode) {
			t.Fatal("resolveSingleOverlayLogicalWork must return true for faultDismissRetrying")
		}
		hc.Settle()
		assertNoVerifyErr(t, hc)
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
		if !hc.ModalActive() || ovNode.overlayCold().faultActive || ovNode.overlayCold().faultDismiss != faultDismissIdle {
			t.Fatalf("healed modal must stay open in Idle after zero-frame retry+Escape: active=%v fault=%v phase=%d",
				hc.ModalActive(), ovNode.overlayCold().faultActive, ovNode.overlayCold().faultDismiss)
		}
		if _, err := hc.Inspect("zero-frame-healed"); err != nil {
			t.Fatalf("expected healed content: %v", err)
		}
	})

	t.Run("retrying_deactivate_core_clears_lock_on_anchor_invalid_self_cycle_and_max_rounds", func(t *testing.T) {
		t.Parallel()
		// Legitimate end-to-end flow (no private field tampering):
		// active fault modal -> Escape -> OnDismiss calls retry() + switches to one of 4 deactivation/rejection
		// modes -> Retrying passes gate into anchor/classifyRemainingOverlays -> deactivateOverlayCore clears to Idle
		// -> exact ov.state and ov.lastDiagSig.code asserted -> valid anchor + healed content reopens cleanly!
		type deactCase struct {
			name      string
			wantState overlayState
			wantDiag  overlayRejectCode
		}
		cases := []deactCase{
			{name: "anchorInvalid", wantState: overlayInactive},
			{name: "anchorSelfRejected", wantState: overlayRejected, wantDiag: ovRejectSelfAnchor},
			{name: "anchorCycle", wantState: overlayRejected, wantDiag: ovRejectAnchorCycle},
			{name: "maxRounds", wantState: overlayRejected, wantDiag: ovRejectMaxRounds},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				broken := NewState(true)
				deactMode := NewState(0) // 0=active fault modal on valid anchor, 1=deactivation/rejection, 2=healed
				validAnchor := NewRef()
				selfRef := NewRef()
				cycRefA, cycRefB := NewRef(), NewRef()
				chainRefs := make([]*Ref, maxOverlayRounds+2)
				for i := range chainRefs {
					chainRefs[i] = NewRef()
				}
				rootPt := Point{X: 10, Y: 10}
				cycPt := Point{X: 160, Y: 10}
				var retryFn func()

				hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
					Width:  400,
					Height: 300,
					Root: Func(func(cx *Cx) Element {
						m := deactMode.Get(cx)
						var anchorHost Element
						if !(tc.name == "anchorInvalid" && m == 1) {
							anchorHost = Div().Ref(validAnchor).Style(NewStyle().Width(40).Height(20).Build())
						}
						spec := OverlaySpec{
							Modal:     true,
							AnchorRef: validAnchor,
							OnDismiss: func(*Cx) {
								if retryFn != nil {
									retryFn()
								}
								deactMode.Set(1)
							},
							Content: func(cx2 *Cx) Element {
								if tc.name == "anchorSelfRejected" {
									return Div().Ref(selfRef).Style(plain).Child(
										ErrorBoundary(
											func(cx3 *Cx) Element {
												if broken.Get(cx3) {
													panic("self-rej-boom")
												}
												return Div().Style(plain).ID("reopened-ok")
											},
											func(_ error, retry func()) Element {
												if retryFn == nil {
													retryFn = retry
												}
												return Div().Style(plain)
											},
										),
									)
								}
								if tc.name == "anchorCycle" {
									return Div().Ref(cycRefA).Style(plain).Child(
										ErrorBoundary(
											func(cx3 *Cx) Element {
												if broken.Get(cx3) {
													panic("cyc-boom")
												}
												return Div().Style(plain).ID("reopened-ok")
											},
											func(_ error, retry func()) Element {
												if retryFn == nil {
													retryFn = retry
												}
												return Div().Style(plain)
											},
										),
									)
								}
								return ErrorBoundary(
									func(cx3 *Cx) Element {
										if broken.Get(cx3) {
											panic("deact-clear-boom")
										}
										return Div().Style(plain).ID("reopened-ok")
									},
									func(_ error, retry func()) Element {
										if retryFn == nil {
											retryFn = retry
										}
										return Div().Style(plain)
									},
								)
							},
						}
						var extras []Element
						if tc.name == "anchorCycle" {
							// Keep partner overlay mounted from frame 1 so cycRefB is bound before switching to mutual cycle!
							partnerSpec := OverlaySpec{
								Content: func(*Cx) Element { return Div().Ref(cycRefB).Style(plain) },
							}
							if m == 1 {
								spec.AnchorRef = cycRefB
								partnerSpec.AnchorRef = cycRefA
							} else {
								partnerSpec.Position = &cycPt
							}
							extras = append(extras, Overlay(partnerSpec))
						}
						if m == 1 {
							switch tc.name {
							case "anchorSelfRejected":
								spec.AnchorRef = selfRef
							case "maxRounds":
								// Reverse declaration order forces 1 layer per round: chain[0..maxOverlayRounds-1] consume all
								// maxOverlayRounds=8 rounds so chainRefs[maxOverlayRounds-1] is bound & ready when the loop
								// ends, placing the modal in classifyRemainingOverlays' maxRoundsSet (ovRejectMaxRounds)!
								spec.AnchorRef = chainRefs[maxOverlayRounds-1]
								for i := maxOverlayRounds - 1; i >= 1; i-- {
									idx := i
									extras = append(extras, Overlay(OverlaySpec{
										AnchorRef: chainRefs[idx-1],
										Content:   func(*Cx) Element { return Div().Ref(chainRefs[idx]).Style(plain) },
									}))
								}
								extras = append(extras, Overlay(OverlaySpec{
									Position: &rootPt,
									Content:  func(*Cx) Element { return Div().Ref(chainRefs[0]).Style(plain) },
								}))
							}
						}
						children := make([]Element, 0, 2+len(extras))
						children = append(children, anchorHost, Overlay(spec))
						children = append(children, extras...)
						return Column(children...)
					}),
				})
				assertNoVerifyErr(t, hc)
				ovNode := findOverlayHost(hc.win.pipeline.tree.rootNode())
				if !hc.ModalActive() || !ovNode.overlayCold().faultActive || retryFn == nil {
					t.Fatalf("%s: expected active fault modal with retryFn before Escape", tc.name)
				}
				// Step 1: Escape triggers OnDismiss -> retry() sets Retrying + switches to deactivation/rejection mode!
				hc.win.sendKey(KeyEvent{Key: KeyEscape})
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s: VerifyIncremental after deactivation/rejection: %v", tc.name, err)
				}
				ov := ovNode.overlayCold()
				if ov.faultDismiss != faultDismissIdle {
					t.Fatalf("%s: deactivateOverlayCore must clear Retrying -> Idle, got %d", tc.name, ov.faultDismiss)
				}
				if ov.state != tc.wantState {
					t.Fatalf("%s: ov.state = %v, want %v", tc.name, ov.state, tc.wantState)
				}
				if tc.wantState == overlayRejected {
					if !ov.hasDiagSig || ov.lastDiagSig.code != tc.wantDiag {
						t.Fatalf("%s: ov.lastDiagSig = (has=%v code=%v), want code=%v", tc.name, ov.hasDiagSig, ov.lastDiagSig.code, tc.wantDiag)
					}
				} else if ov.hasDiagSig {
					t.Fatalf("%s: expected silent inactive without diagSig, got %+v", tc.name, ov.lastDiagSig)
				}
				// Step 2: restore valid anchor and healthy content -> modal reopens cleanly!
				broken.Set(false)
				deactMode.Set(2)
				hc.Settle()
				assertNoVerifyErr(t, hc)
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("%s: VerifyIncremental after reopen: %v", tc.name, err)
				}
				if !hc.ModalActive() {
					t.Fatalf("%s: modal must reopen healthy after deactivation cleared lock", tc.name)
				}
				if _, err := hc.Inspect("reopened-ok"); err != nil {
					t.Fatalf("%s: expected reopened-ok content: %v", tc.name, err)
				}
			})
		}
	})
}

func TestModalFaultCloseBtnThemeFocusAndRestartInheritance(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	th1 := *LightTheme()
	th2 := th1
	th2.Focus = RGBA(0xff0080, 0.9)

	app := NewApp()
	app.SetTheme(&th1)
	crashSibling := NewState(false)
	unrelated := NewState(0)
	sibPt := Point{X: 12, Y: 12}

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  360,
		Height: 260,
		Root: Column(
			Overlay(OverlaySpec{
				Modal: true,
				Scrim: true,
				Content: func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic("close-theme-boom") },
						func(error, func()) Element { return Div().Style(plain) },
					)
				},
			}),
			ErrorBoundary(
				func(*Cx) Element {
					return Overlay(OverlaySpec{
						Position: &sibPt,
						Content: func(cx *Cx) Element {
							if crashSibling.Get(cx) {
								panic("sib-restart-during-theme-focus")
							}
							return Div().Style(NewStyle().Width(30).Height(20).Build())
						},
					})
				},
				func(error, func()) Element { return Div().Style(NewStyle().Width(30).Height(20).Build()) },
			),
			Func(func(cx *Cx) Element {
				_ = unrelated.Get(cx)
				return Overlay(OverlaySpec{Content: nil})
			}),
		),
	})
	assertNoVerifyErr(t, hc)
	_, closeBtn := activeFaultEscapeCloseNode(hc.win.pipeline.tree)
	if closeBtn == nil {
		t.Fatal("expected closeBtn on fault modal")
	}
	// Focus closeBtn via keyboard Tab so focus ring is visible.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if hc.FocusedNode() != uint64(closeBtn.id) {
		t.Fatalf("expected closeBtn %d focused, got %d", closeBtn.id, hc.FocusedNode())
	}

	// Switch ONLY Theme.Focus AND trigger sibling Overlay crash (needMainRestart) in the same frame!
	// closeBtn.addInhDirtyMask(inhTheme) must survive the restart and repaint the focus ring in th2.Focus.
	paintsBeforeTheme := hc.Counters().Paints
	app.SetTheme(&th2)
	crashSibling.Set(true)
	hc.Frame()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Theme.Focus + sibling restart: %v", err)
	}
	if hc.Counters().Paints <= paintsBeforeTheme {
		t.Fatalf("expected focus ring repaint on Theme.Focus switch: paints %d -> %d", paintsBeforeTheme, hc.Counters().Paints)
	}
	if hc.FocusedNode() != uint64(closeBtn.id) {
		t.Fatalf("closeBtn %d must remain focused after Theme.Focus + sibling restart, got %d", closeBtn.id, hc.FocusedNode())
	}
	wantFocusCol := toSceneColor(th2.Focus.Resolve(&th2))
	wantFocusRect := toSceneRect(expandRect(closeBtn.bounds, focusRingWidth))
	foundFocusQuad := false
	for _, q := range hc.win.pipeline.render.presentedScene().Quads {
		if q.Bounds == wantFocusRect && q.BorderColor == wantFocusCol && q.BorderWidth == focusRingWidth {
			foundFocusQuad = true
			break
		}
	}
	if !foundFocusQuad {
		t.Fatalf("expected exact focus ring quad Bounds=%+v BorderColor=%+v BorderWidth=%v on closeBtn",
			wantFocusRect, wantFocusCol, focusRingWidth)
	}

	// Unrelated non-theme frame forcing runOverlaySlowPath must NOT repaint (visualStale == false)!
	paintsBeforeUnrelated := hc.Counters().Paints
	unrelated.Set(1)
	hc.Frame()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after unrelated slow-path frame: %v", err)
	}
	if hc.Counters().Paints != paintsBeforeUnrelated {
		t.Fatalf("non-theme unrelated slow-path frame must not repaint focused closeBtn: paints %d -> %d",
			paintsBeforeUnrelated, hc.Counters().Paints)
	}
}

func TestModalSiblingMultiCloseFocusRestore(t *testing.T) {
	t.Parallel()
	plain := NewStyle().Width(100).Height(40).Build()
	showM1 := NewState(false)
	showM2 := NewState(false)

	hc := newOverlayOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  360,
		Height: 260,
		Root: Func(func(cx *Cx) Element {
			var m1, m2 Element
			if showM1.Get(cx) {
				m1 = Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Div().Focusable(true).Style(plain).ID("sib-m1-btn")
					},
				})
			}
			if showM2.Get(cx) {
				m2 = Overlay(OverlaySpec{
					Modal:        true,
					FocusOnOpen:  true,
					RestoreFocus: true,
					Content: func(*Cx) Element {
						return Div().Focusable(true).Style(plain).ID("sib-m2-btn")
					},
				})
			}
			return Column(
				Div().Focusable(true).Style(plain).ID("main-origin-btn"),
				m1,
				m2,
			)
		}),
	})
	assertNoVerifyErr(t, hc)

	mainInfo, err := hc.Inspect("main-origin-btn")
	if err != nil {
		t.Fatal(err)
	}
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Settle()
	if hc.FocusedNode() != mainInfo.NodeID {
		t.Fatalf("expected main-origin-btn %d focused, got %d", mainInfo.NodeID, hc.FocusedNode())
	}

	// Open independent sibling modal M1 -> focuses sib-m1-btn, records returnFocus=main-origin-btn.
	showM1.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	m1Btn, err := hc.Inspect("sib-m1-btn")
	if err != nil {
		t.Fatal(err)
	}
	if hc.FocusedNode() != m1Btn.NodeID {
		t.Fatalf("expected sib-m1-btn %d focused, got %d", m1Btn.NodeID, hc.FocusedNode())
	}

	// Open independent sibling modal M2 -> focuses sib-m2-btn, records returnFocus=sib-m1-btn.
	showM2.Set(true)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	m2Btn, err := hc.Inspect("sib-m2-btn")
	if err != nil {
		t.Fatal(err)
	}
	if hc.FocusedNode() != m2Btn.NodeID {
		t.Fatalf("expected sib-m2-btn %d focused, got %d", m2Btn.NodeID, hc.FocusedNode())
	}

	// Close BOTH sibling modals M1 and M2 in the same frame!
	// M2's prevFocusOverlays only contains M2 (whose returnFocus=sib-m1-btn is dead);
	// syncAndPruneOverlayStack must fall through closedEntries from prevActiveModalID to M1 and restore main-origin-btn!
	showM1.Set(false)
	showM2.Set(false)
	hc.Settle()
	assertNoVerifyErr(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after sibling multi-close: %v", err)
	}
	if hc.FocusedNode() != mainInfo.NodeID {
		t.Fatalf("same-frame close of sibling modals M1+M2 must restore focus to main-origin-btn %d, got %d",
			mainInfo.NodeID, hc.FocusedNode())
	}
}
