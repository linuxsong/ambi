package core

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

type lifecycleRecorder struct {
	events []string
}

type probeComp struct {
	name      string
	rec       *lifecycleRecorder
	buildCnt  *int
	mountFn   func(cx *Cx)
	buildFn   func(cx *Cx) Element
	unmountFn func()
}

func (p *probeComp) Build(cx *Cx) Element {
	if p.buildCnt != nil {
		*p.buildCnt++
	}
	if p.buildFn != nil {
		return p.buildFn(cx)
	}
	return Text(p.name)
}

func (p *probeComp) OnMount(cx *Cx) {
	if p.rec != nil {
		p.rec.events = append(p.rec.events, "mount:"+p.name)
	}
	if p.mountFn != nil {
		p.mountFn(cx)
	}
}

func (p *probeComp) OnUnmount() {
	if p.rec != nil {
		p.rec.events = append(p.rec.events, "unmount:"+p.name)
	}
	if p.unmountFn != nil {
		p.unmountFn()
	}
}

func expectPanicIs(t *testing.T, target error, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic %v, got none", target)
		}
		err, ok := r.(error)
		if !ok || !errors.Is(err, target) {
			t.Fatalf("panic = %v (%T), want %v", r, r, target)
		}
	}()
	fn()
}

func expectLifecyclePhasePanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected lifecyclePhaseError panic, got none")
		}
		if _, ok := r.(lifecyclePhaseError); !ok {
			t.Fatalf("panic = %v (%T), want lifecyclePhaseError", r, r)
		}
	}()
	fn()
}

func TestContainerBuildersPaintBindingsAndNilReceivers(t *testing.T) {
	t.Parallel()
	var nilDiv *DivElement
	var nilText *TextElement
	if nilDiv.Style().Paint(PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").Key("k").GlobalKey(NewGlobalKey()).Child(nil).Children(nil) != nil {
		t.Fatal("nil DivElement chain must stay nil")
	}
	if nilText.Style().Paint(PaintBindings{}).Ref(nil).Private().ID("x").ScopeID("s").Key("k").GlobalKey(NewGlobalKey()) != nil {
		t.Fatal("nil TextElement chain must stay nil")
	}
	var nilBuilder *LayoutBuilderElement
	if nilBuilder.Style().Paint(PaintBindings{}).Ref(nil).Private().Disabled(true).ID("x").ScopeID("s").Key("k").GlobalKey(NewGlobalKey()) != nil {
		t.Fatal("nil LayoutBuilderElement chain must stay nil")
	}

	op := NewState[float32](0.5)
	s1 := NewStyle().Padding(4).Build()
	s2 := NewStyle().Background(ColorSurface).Build()
	tree := newTreeStore(NewApp())
	r := NewRef()
	build := func(pb PaintBindings) Element {
		return Grid(
			Row(Div().Ref(r).Paint(pb)).Child(nil).Children(emptySlotSingleton, Div().Style(s2)),
			Column(Text("hi").Style(s1, s2).Paint(pb)),
		)
	}

	tree.runRoot(build(PaintBindings{Opacity: op}), true)
	divNode := tree.arena.resolve(r.NodeID())
	if divNode == nil || !divNode.hasPaintBindings() {
		t.Fatal("expected paint bindings on Div")
	}
	rowNode := tree.rootNode().children[0]
	if len(rowNode.children) != 2 {
		t.Fatalf("row children = %d, want 2 (nil/emptySlot occupy slots only)", len(rowNode.children))
	}
	if rowNode.children[1].cold == nil || rowNode.children[1].cold.slotIndex != 3 {
		t.Fatalf("trailing Div slotIndex = %+v, want cold slotIndex 3", rowNode.children[1].cold)
	}

	// Empty PaintBindings clears bindings.
	tree.runRoot(build(PaintBindings{}), true)
	divNode = tree.arena.resolve(r.NodeID())
	if divNode == nil || divNode.hasPaintBindings() {
		t.Fatal("empty PaintBindings must clear previous bindings")
	}
}

func TestExtendedDeclarationRecordingEachListAndRootSub(t *testing.T) {
	t.Parallel()
	list := NewList("a", "b")
	rowBuilds := make(map[string]int)

	// 1. Top-level Div(EachList(list, ...)) must subscribe list to rootSub.
	tree := newTreeStore(NewApp())
	rootEl := Div(
		EachList(list, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
			rowBuilds[s]++
			return Text(s).Key(s)
		}),
	)
	tree.runRoot(rootEl, false)
	if got := len(tree.rootNode().children); got != 2 {
		t.Fatalf("initial len = %d, want 2", got)
	}
	idA := tree.rootNode().children[0].id
	idB := tree.rootNode().children[1].id

	list.Splice(2, 0, "c")
	tree.runRoot(rootEl, false)
	if got := len(tree.rootNode().children); got != 3 {
		t.Fatalf("after insert len = %d, want 3", got)
	}
	if tree.rootNode().children[0].id != idA || tree.rootNode().children[1].id != idB {
		t.Fatal("existing rows must reuse NodeIDs on splice insert")
	}

	list.Splice(0, 1)
	tree.runRoot(rootEl, false)
	if got := len(tree.rootNode().children); got != 2 {
		t.Fatalf("after delete len = %d, want 2", got)
	}
	if tree.rootNode().children[0].id != idB {
		t.Fatal("row 'b' must keep its NodeID after deleting 'a'")
	}

	// 2. Component whose Build never calls list.Len directly still reacts via extended recording.
	compList := NewList("x", "y")
	compTree := newTreeStore(NewApp())
	compRoot := Mount(func(*InitContext) *probeComp {
		return &probeComp{
			name: "host",
			buildFn: func(*Cx) Element {
				return Div(EachList(compList, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
					return Text(s)
				}))
			},
		}
	})
	compTree.runRoot(compRoot, false)
	hostDiv := compTree.rootNode().children[0]
	idX := hostDiv.children[0].id
	compList.Splice(1, 0, "m")
	compTree.runRoot(compRoot, false)
	hostDiv = compTree.rootNode().children[0]
	if len(hostDiv.children) != 3 {
		t.Fatalf("component EachList len = %d, want 3", len(hostDiv.children))
	}
	if hostDiv.children[0].id != idX {
		t.Fatal("component EachList row 'x' must be reused")
	}
}

func TestTopLevelFuncSkipIfCleanAndRootSubComputedCutoff(t *testing.T) {
	t.Parallel()
	// 1. Top-level Func stays skipped when only a deep child component is dirty.
	childState := NewState(0)
	topRuns := 0
	childRuns := 0
	tree := newTreeStore(NewApp())
	rootEl := Func(func(*Cx) Element {
		topRuns++
		return Div(Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name:     "leaf",
				buildCnt: &childRuns,
				buildFn: func(cx *Cx) Element {
					return Text(fmt.Sprintf("%d", childState.Get(cx)))
				},
			}
		}))
	})
	tree.runRoot(rootEl, false)
	if topRuns != 1 || childRuns != 1 {
		t.Fatalf("initial runs: top=%d child=%d, want 1/1", topRuns, childRuns)
	}
	childState.Set(1)
	tree.runRoot(rootEl, false)
	if topRuns != 1 || childRuns != 2 {
		t.Fatalf("after child update: top=%d child=%d, want 1/2", topRuns, childRuns)
	}

	// 2. rootSub depending on Computed short-circuits Check->Clean without re-running root.
	raw := NewState(2)
	parity := NewComputed(func(rc ReadContext) int { return raw.Get(rc) % 2 })
	srcRuns := 0
	var rootFn func() Element
	parityTree := newTreeStore(NewApp())
	rootFn = func() Element {
		srcRuns++
		return Div(Each([]int{0}, func(int) string { return "k" }, func(cx *Cx, _ int, _ int) Element {
			return Text(fmt.Sprintf("p=%d", parity.Get(cx)))
		}))
	}
	parityTree.runRoot(rootFn(), false)
	if srcRuns != 1 {
		t.Fatalf("srcRuns = %d, want 1", srcRuns)
	}
	// Changing raw 2 -> 4 leaves parity == 0: rootSub must transition Check->Clean and skip rebuild.
	raw.Set(4)
	parityTree.runRoot(Div(Text("must-not-run")), false)
	if got := parityTree.rootNode().children[0].cold.text.content; got != "p=0" {
		t.Fatalf("rootSub Check->Clean failed, content = %q", got)
	}
	// Changing raw 4 -> 5 flips parity 0 -> 1: rootSub upgrades to computedDirty and runs.
	raw.Set(5)
	parityTree.runRoot(rootFn(), false)
	if srcRuns != 2 {
		t.Fatalf("expected root rebuild when Computed changed, srcRuns = %d", srcRuns)
	}
	if got := parityTree.rootNode().children[0].cold.text.content; got != "p=1" {
		t.Fatalf("updated content = %q, want p=1", got)
	}
}

func TestGlobalKeyClearReplaceAndLegalMigrations(t *testing.T) {
	t.Parallel()
	// 1. Removing / overwriting GlobalKey clears old mapping immediately.
	gk1, gk2 := NewGlobalKey(), NewGlobalKey()
	tree := newTreeStore(NewApp())
	tree.runRoot(Div(Div().GlobalKey(gk1)), true)
	if !tree.globalKeys[scopedGlobalKey{key: gk1}].Valid() {
		t.Fatal("gk1 should be registered")
	}
	tree.runRoot(Div(Div().GlobalKey(gk2)), true)
	if _, ok := tree.globalKeys[scopedGlobalKey{key: gk1}]; ok {
		t.Fatal("old gk1 must be cleared on overwrite")
	}
	if !tree.globalKeys[scopedGlobalKey{key: gk2}].Valid() {
		t.Fatal("new gk2 should be registered")
	}
	tree.runRoot(Div(Div()), true)
	if _, ok := tree.globalKeys[scopedGlobalKey{key: gk2}]; ok {
		t.Fatal("gk2 must be cleared on removal")
	}

	// 2. Replacing GlobalKey with a different node kind unmounts the old instance.
	rec := &lifecycleRecorder{}
	gkSwap := NewGlobalKey()
	tree.runRoot(Div(Mount(func(*InitContext) *probeComp {
		return &probeComp{name: "old", rec: rec}
	}).GlobalKey(gkSwap)), true)
	oldID := tree.globalKeys[scopedGlobalKey{key: gkSwap}]
	tree.runRoot(Div(Text("new").GlobalKey(gkSwap)), true)
	if tree.globalKeys[scopedGlobalKey{key: gkSwap}] == oldID {
		t.Fatal("type change must allocate new NodeID")
	}
	if !slices.Equal(rec.events, []string{"mount:old", "unmount:old"}) {
		t.Fatalf("events = %v, want mount:old then unmount:old", rec.events)
	}

	// 3. Legal Left->Right and Right->Left cross-parent migrations preserve instance (0 unmount / 0 mount).
	gkMove := NewGlobalKey()
	moveRec := &lifecycleRecorder{}
	onLeft := NewState(true)
	makeMover := func() Element {
		return Mount(func(*InitContext) *probeComp {
			return &probeComp{name: "mover", rec: moveRec}
		}).GlobalKey(gkMove)
	}
	mTree := newTreeStore(NewApp())
	rootEl := Func(func(cx *Cx) Element {
		if onLeft.Get(cx) {
			return Row(Div(makeMover()), Div())
		}
		return Row(Div(), Div(makeMover()))
	})
	mTree.runRoot(rootEl, false)
	origID := mTree.globalKeys[scopedGlobalKey{key: gkMove}]
	onLeft.Set(false)
	mTree.runRoot(rootEl, false)
	if mTree.globalKeys[scopedGlobalKey{key: gkMove}] != origID {
		t.Fatal("Left->Right migration changed NodeID")
	}
	onLeft.Set(true)
	mTree.runRoot(rootEl, false)
	if mTree.globalKeys[scopedGlobalKey{key: gkMove}] != origID {
		t.Fatal("Right->Left migration changed NodeID")
	}
	if !slices.Equal(moveRec.events, []string{"mount:mover"}) {
		t.Fatalf("migration events = %v, want only single mount:mover", moveRec.events)
	}
}

func TestGlobalKeyDuplicateMatrixAndDeepNestedRescue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "left_dirty_right_clean",
			run: func(t *testing.T) {
				t.Helper()
				gk := NewGlobalKey()
				leftTrig := NewState(false)
				tree := newTreeStore(NewApp())
				root := Row(
					Func(func(cx *Cx) Element {
						if leftTrig.Get(cx) {
							return Div().GlobalKey(gk)
						}
						return nil
					}),
					Func(func(*Cx) Element { return Div().GlobalKey(gk) }),
				)
				tree.runRoot(root, false)
				leftTrig.Set(true)
				expectPanicIs(t, errDuplicateGlobalKey, func() { tree.runRoot(root, false) })
			},
		},
		{
			name: "left_clean_right_dirty",
			run: func(t *testing.T) {
				t.Helper()
				gk := NewGlobalKey()
				rightTrig := NewState(false)
				tree := newTreeStore(NewApp())
				root := Row(
					Func(func(*Cx) Element { return Div().GlobalKey(gk) }),
					Func(func(cx *Cx) Element {
						if rightTrig.Get(cx) {
							return Div().GlobalKey(gk)
						}
						return nil
					}),
				)
				tree.runRoot(root, false)
				rightTrig.Set(true)
				expectPanicIs(t, errDuplicateGlobalKey, func() { tree.runRoot(root, false) })
			},
		},
		{
			name: "both_dirty_left_steals_right_clean_descendant",
			run: func(t *testing.T) {
				t.Helper()
				gk := NewGlobalKey()
				leftTrig := NewState(false)
				rightTrig := NewState(0)
				tree := newTreeStore(NewApp())
				root := Row(
					Func(func(cx *Cx) Element {
						if leftTrig.Get(cx) {
							return Div().GlobalKey(gk)
						}
						return nil
					}),
					Func(func(cx *Cx) Element {
						_ = rightTrig.Get(cx)
						return Div(Mount(func(*InitContext) *probeComp {
							return &probeComp{
								name: "right-clean-inner",
								buildFn: func(*Cx) Element {
									return Div().GlobalKey(gk)
								},
							}
						}))
					}),
				)
				tree.runRoot(root, false)
				leftTrig.Set(true)
				rightTrig.Set(1)
				expectPanicIs(t, errDuplicateGlobalKey, func() { tree.runRoot(root, false) })
			},
		},
		{
			name: "left_type_change_claims_right_global_key",
			run: func(t *testing.T) {
				t.Helper()
				gk := NewGlobalKey()
				leftTrig := NewState(false)
				tree := newTreeStore(NewApp())
				root := Row(
					Func(func(cx *Cx) Element {
						if leftTrig.Get(cx) {
							return Text("stolen").GlobalKey(gk)
						}
						return nil
					}),
					Func(func(*Cx) Element { return Div().GlobalKey(gk) }),
				)
				tree.runRoot(root, false)
				leftTrig.Set(true)
				expectPanicIs(t, errDuplicateGlobalKey, func() { tree.runRoot(root, false) })
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}

	// Unmounting plain ContainerA -> X(gk1) -> ChildY -> Z(gk2) while right sibling
	// rescues deep Z(gk2) must keep Z alive and unmount ContainerA/X/ChildY cleanly.
	t.Run("unmount_outer_container_rescuing_deep_global_key", func(t *testing.T) {
		t.Parallel()
		gk1, gk2 := NewGlobalKey(), NewGlobalKey()
		rec := &lifecycleRecorder{}
		rescued := NewState(false)
		mk := func(name string, gk GlobalKey, child Element) Element {
			el := Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name: name,
					rec:  rec,
					buildFn: func(*Cx) Element {
						return child
					},
				}
			})
			if gk.Valid() {
				el = el.GlobalKey(gk)
			}
			return el
		}

		tree := newTreeStore(NewApp())
		root := Func(func(cx *Cx) Element {
			if !rescued.Get(cx) {
				return Row(
					Div(mk("ContainerA", GlobalKey{}, mk("X", gk1, mk("ChildY", GlobalKey{}, mk("Z", gk2, Text("z")))))),
					Div(),
				)
			}
			return Row(
				Div(),
				Div(mk("Z", gk2, Text("z"))),
			)
		})
		tree.runRoot(root, false)
		zID := tree.globalKeys[scopedGlobalKey{key: gk2}]
		rec.events = nil

		rescued.Set(true)
		tree.runRoot(root, false)
		if tree.globalKeys[scopedGlobalKey{key: gk2}] != zID {
			t.Fatal("rescued deep node Z lost its NodeID")
		}
		if _, ok := tree.globalKeys[scopedGlobalKey{key: gk1}]; ok {
			t.Fatal("unmounted X(gk1) must be deleted from globalKeys")
		}
		want := []string{"unmount:ChildY", "unmount:X", "unmount:ContainerA"}
		if !slices.Equal(rec.events, want) {
			t.Fatalf("unmount events = %v, want %v", rec.events, want)
		}
	})
}

func TestEnvironmentThemeDirectionAndOnMountScope(t *testing.T) {
	t.Parallel()
	intKey := NewEnvironmentKey(7)
	otherKey := NewEnvironmentKey(1)

	// 1. Dynamic WithEnvironment update crosses a clean middle component without rebuilding it.
	midBuilds := 0
	var leafVal int
	envVal := NewState(10)
	tree := newTreeStore(NewApp())
	root := Func(func(cx *Cx) Element {
		return WithEnvironment(intKey, envVal.Get(cx),
			Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name:     "mid",
					buildCnt: &midBuilds,
					buildFn: func(*Cx) Element {
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{
								name: "leaf",
								buildFn: func(lcx *Cx) Element {
									leafVal = ReadEnvironment(lcx, intKey)
									return Text(fmt.Sprintf("%d", leafVal))
								},
							}
						})
					},
				}
			}),
		)
	})
	tree.runRoot(root, false)
	if leafVal != 10 || midBuilds != 1 {
		t.Fatalf("initial: leaf=%d midBuilds=%d, want 10/1", leafVal, midBuilds)
	}
	envVal.Set(25)
	tree.runRoot(root, false)
	if leafVal != 25 || midBuilds != 1 {
		t.Fatalf("after update: leaf=%d midBuilds=%d, want 25/1", leafVal, midBuilds)
	}

	// 2. Stacked same-key overrides on the same node and removal wake consumers accurately.
	outerEnv := NewState(1)
	innerEnv := NewState(2)
	showInner := NewState(true)
	var stackedVal int
	sTree := newTreeStore(NewApp())
	sRoot := Func(func(cx *Cx) Element {
		child := Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name: "consumer",
				buildFn: func(lcx *Cx) Element {
					stackedVal = ReadEnvironment(lcx, otherKey)
					return Text(fmt.Sprintf("%d", stackedVal))
				},
			}
		})
		if showInner.Get(cx) {
			return WithEnvironment(otherKey, outerEnv.Get(cx), WithEnvironment(otherKey, innerEnv.Get(cx), child))
		}
		return WithEnvironment(otherKey, outerEnv.Get(cx), child)
	})
	sTree.runRoot(sRoot, false)
	if stackedVal != 2 {
		t.Fatalf("stackedVal = %d, want 2", stackedVal)
	}
	innerEnv.Set(9)
	sTree.runRoot(sRoot, false)
	if stackedVal != 9 {
		t.Fatalf("stackedVal after inner update = %d, want 9", stackedVal)
	}
	showInner.Set(false)
	sTree.runRoot(sRoot, false)
	if stackedVal != 1 {
		t.Fatalf("stackedVal after inner removal = %d, want 1", stackedVal)
	}

	// 3. Reading default environment value then dynamically adding WithEnvironment wakes only that subtree.
	addScope := NewState(false)
	var scopedVal, siblingVal int
	siblingBuilds := 0
	dTree := newTreeStore(NewApp())
	dRoot := Func(func(cx *Cx) Element {
		var left Element = Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name: "left",
				buildFn: func(lcx *Cx) Element {
					scopedVal = ReadEnvironment(lcx, intKey)
					return Text("l")
				},
			}
		})
		if addScope.Get(cx) {
			left = WithEnvironment(intKey, 99, left)
		}
		right := Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name:     "right",
				buildCnt: &siblingBuilds,
				buildFn: func(lcx *Cx) Element {
					siblingVal = ReadEnvironment(lcx, intKey)
					return Text("r")
				},
			}
		})
		return Row(left, right)
	})
	dTree.runRoot(dRoot, false)
	if scopedVal != 7 || siblingVal != 7 || siblingBuilds != 1 {
		t.Fatalf("default env: scoped=%d sibling=%d builds=%d", scopedVal, siblingVal, siblingBuilds)
	}
	addScope.Set(true)
	dTree.runRoot(dRoot, false)
	if scopedVal != 99 || siblingVal != 7 || siblingBuilds != 1 {
		t.Fatalf("added env: scoped=%d sibling=%d builds=%d, want 99/7/1", scopedVal, siblingVal, siblingBuilds)
	}

	// 4. WithTheme(nil, child) preserves outer theme; OnMount sees scoped Theme and Env.
	dark := DarkTheme()
	dark.FontSize = 19
	var mountFont float32
	var mountEnv int
	tTree := newTreeStore(NewApp())
	tTree.runRoot(
		WithTheme(dark,
			WithTheme(nil,
				WithEnvironment(intKey, 42,
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							name: "scoped",
							mountFn: func(cx *Cx) {
								mountFont = cx.Theme().FontSize
								mountEnv = ReadEnvironment(cx, intKey)
							},
						}
					}),
				),
			),
		),
		true,
	)
	if mountFont != 19 || mountEnv != 42 {
		t.Fatalf("OnMount saw font=%v env=%d, want 19/42", mountFont, mountEnv)
	}

	// 5. App.SetTheme / SetLayoutDirection phase guards and Cx.LayoutDirection reactivity.
	app := NewApp()
	app.SetLayoutDirection(LayoutDirection(99))
	if got := app.LayoutDirection(); got != LayoutDirectionLeftToRight {
		t.Fatalf("out-of-range dir resolved to %v, want LTR", got)
	}
	app.withPhase(phaseBuild, func() {
		expectLifecyclePhasePanic(t, func() { app.SetTheme(DarkTheme()) })
		expectLifecyclePhasePanic(t, func() { app.SetLayoutDirection(LayoutDirectionRightToLeft) })
	})
	var seenDir LayoutDirection
	dirBuilds := 0
	dirTree := newTreeStore(app)
	dirRoot := Mount(func(*InitContext) *probeComp {
		return &probeComp{
			name:     "dir",
			buildCnt: &dirBuilds,
			buildFn: func(cx *Cx) Element {
				seenDir = cx.LayoutDirection()
				return Text("d")
			},
		}
	})
	dirTree.runRoot(dirRoot, false)
	if seenDir != LayoutDirectionLeftToRight || dirBuilds != 1 {
		t.Fatalf("initial dir=%v builds=%d", seenDir, dirBuilds)
	}
	app.SetLayoutDirection(LayoutDirectionRightToLeft)
	dirTree.onLayoutDirectionChanged()
	dirTree.runRoot(dirRoot, false)
	if seenDir != LayoutDirectionRightToLeft || dirBuilds != 2 {
		t.Fatalf("updated dir=%v builds=%d, want RTL/2", seenDir, dirBuilds)
	}

	// Global App.SetTheme + onThemeChanged wakes cx.Theme() consumers and marks root dirty.
	var appThemeFont float32
	appThemeBuilds := 0
	themeTree := newTreeStore(app)
	appThemeRoot := Mount(func(*InitContext) *probeComp {
		return &probeComp{
			name:     "app-theme",
			buildCnt: &appThemeBuilds,
			buildFn: func(cx *Cx) Element {
				appThemeFont = cx.Theme().FontSize
				return Text("at")
			},
		}
	})
	themeTree.runRoot(appThemeRoot, true)
	custom := DarkTheme()
	custom.FontSize = 23
	app.SetTheme(custom)
	themeTree.onThemeChanged()
	if themeTree.rootNode().dirty&(dirtyStyle|dirtyPaint) != dirtyStyle|dirtyPaint {
		t.Fatal("onThemeChanged must mark root dirtyStyle|dirtyPaint")
	}
	themeTree.runRoot(appThemeRoot, false)
	if appThemeFont != 23 || appThemeBuilds != 2 {
		t.Fatalf("onThemeChanged got font=%v builds=%d, want 23/2", appThemeFont, appThemeBuilds)
	}
}

func TestIDIndexEachCollisionsEmptyKeysAndScopes(t *testing.T) {
	t.Parallel()
	// 1. Adjacent Each blocks sharing identical keys never collide.
	tree := newTreeStore(NewApp())
	row := func(_ *Cx, _ int, s string) Element { return Text(s).ID("item") }
	tree.runRoot(Column(
		Each([]string{"same"}, func(s string) string { return s }, row),
		Each([]string{"same"}, func(s string) string { return s }, row),
	), true)
	root := tree.rootNode()
	if len(root.children) != 2 || root.children[0].id == root.children[1].id {
		t.Fatalf("adjacent Each rows must have distinct NodeIDs")
	}

	// 2. Empty keys on Keyed, Div, Mounted, and Each are preserved and never collide with unkeyed slot 0.
	mkComp := func(name string) Mounted[*probeComp] {
		return Mount(func(*InitContext) *probeComp { return &probeComp{name: name} })
	}
	kTree := newTreeStore(NewApp())
	kTree.runRoot(Column(Div()), true)
	unkeyedID := kTree.rootNode().children[0].id
	kTree.runRoot(Column(Keyed("", Div())), true)
	emptyKeyedID := kTree.rootNode().children[0].id
	if emptyKeyedID == unkeyedID {
		t.Fatal("Keyed(\"\", Div()) must not reuse unkeyed slot 0")
	}
	kTree.runRoot(Column(Div().Key("")), true)
	if kTree.rootNode().children[0].id != emptyKeyedID {
		t.Fatal("Div().Key(\"\") must match Keyed(\"\", Div())")
	}
	kTree.runRoot(Column(mkComp("k").Key("")), true)
	emptyCompID := kTree.rootNode().children[0].id
	kTree.runRoot(Column(mkComp("k").Key("")), true)
	if kTree.rootNode().children[0].id != emptyCompID {
		t.Fatal("Mount(init).Key(\"\") must reuse stably")
	}
	kTree.runRoot(Column(Each([]string{""}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
		return Text(s)
	})), true)
	emptyRowID := kTree.rootNode().children[0].id
	kTree.runRoot(Column(Each([]string{""}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
		return Text(s)
	})), true)
	if kTree.rootNode().children[0].id != emptyRowID {
		t.Fatal("Each empty key row must reuse stably")
	}

	// 3. Outer Keyed (including empty key) overrides inner Div.Key.
	oTree := newTreeStore(NewApp())
	oTree.runRoot(Column(Keyed("outer", Div().Key("inner")), Keyed("", Div().Key("inner"))), true)
	c0, c1 := oTree.rootNode().children[0], oTree.rootNode().children[1]
	if k, ok := c0.nodeKey(); !ok || k != "outer" {
		t.Fatalf("outer key = (%q, %v), want (\"outer\", true)", k, ok)
	}
	if k, ok := c1.nodeKey(); !ok || k != "" {
		t.Fatalf("outer empty key = (%q, %v), want (\"\", true)", k, ok)
	}

	// 4. Nested WithScopeID escapes segments individually without fake %2F.
	sTree := newTreeStore(NewApp())
	ref := NewRef()
	sTree.runRoot(WithScopeID("a/b", WithScopeID("c", Div().ID("leaf").Ref(ref))), true)
	if got := sTree.ids.pathOf(ref.NodeID()); got != "a%2Fb/c/leaf" {
		t.Fatalf("nested scope path = %q, want a%%2Fb/c/leaf", got)
	}
	if sTree.ids.resolveByPath("a%2Fb/c/leaf") != ref.NodeID() {
		t.Fatal("nested scope path failed round-trip lookup")
	}

	// 5. Deleting first anonymous Each row keeps subsequent row paths stable.
	aTree := newTreeStore(NewApp())
	r1, r2 := NewRef(), NewRef()
	buildAnon := func(keys []string) Element {
		return Column(Each(keys, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
			el := Div()
			switch s {
			case "r1":
				el.Ref(r1)
			case "r2":
				el.Ref(r2)
			}
			return el
		}))
	}
	aTree.runRoot(buildAnon([]string{"r0", "r1", "r2"}), true)
	p1Before := aTree.ids.pathOf(r1.NodeID())
	p2Before := aTree.ids.pathOf(r2.NodeID())
	aTree.runRoot(buildAnon([]string{"r1", "r2"}), true)
	if aTree.ids.pathOf(r1.NodeID()) != p1Before || aTree.ids.pathOf(r2.NodeID()) != p2Before {
		t.Fatalf("row paths drifted: r1 %q->%q, r2 %q->%q", p1Before, aTree.ids.pathOf(r1.NodeID()), p2Before, aTree.ids.pathOf(r2.NodeID()))
	}

	// 6. Strict duplicate detection vs lenient #N and Each #dupN skipping literal collisions.
	strictTree := newTreeStore(NewApp())
	strictTree.runRoot(Column(Div().ID("dup"), Div().ID("dup")), true)
	if len(strictTree.ids.duplicateErrors) != 1 {
		t.Fatalf("strict duplicateErrors = %d, want 1", len(strictTree.ids.duplicateErrors))
	}

	lenient := newTreeStore(NewApp())
	lenient.allowDuplicateIDs = true
	d0, d1, d2 := NewRef(), NewRef(), NewRef()
	lenient.runRoot(Column(
		Div().ID("a").Ref(d0),
		Div().ID("a").Ref(d1),
		Div().ID("a#2").Ref(d2),
		Each([]string{"x", "x", "x#dup2"}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
			return Text(s).ID("row")
		}),
	), true)
	if len(lenient.ids.duplicateErrors) != 0 {
		t.Fatalf("lenient mode must not record duplicateErrors, got %v", lenient.ids.duplicateErrors)
	}
	for id, p := range lenient.ids.pathByID {
		if got := lenient.ids.resolveByPath(p); got != id {
			t.Fatalf("path round-trip broken for %q: got %d want %d", p, got, id)
		}
	}
	if lenient.ids.pathOf(d2.NodeID()) != "a#2" || lenient.ids.pathOf(d1.NodeID()) != "a#3" {
		t.Fatalf("literal collision dodge failed: d1=%q d2=%q", lenient.ids.pathOf(d1.NodeID()), lenient.ids.pathOf(d2.NodeID()))
	}
	rChildren := lenient.rootNode().children
	if len(rChildren) != 6 {
		t.Fatalf("lenient children = %d, want 6", len(rChildren))
	}
	wantEachPaths := []string{"x/row", "x#dup3/row", "x#dup2/row"}
	for i, wantPath := range wantEachPaths {
		gotPath := lenient.ids.pathOf(rChildren[3+i].id)
		if gotPath != wantPath {
			t.Fatalf("each row[%d] path = %q, want %q", i, gotPath, wantPath)
		}
	}
}

func TestLifecycleOrderingAndControlFlowGuards(t *testing.T) {
	t.Parallel()
	// 1. Pre-order mount + Effect activation, post-order LIFO cleanup -> unmount, discard 0 unmount.
	rec := &lifecycleRecorder{}
	show := NewState(true)
	tree := newTreeStore(NewApp())
	root := Func(func(cx *Cx) Element {
		if !show.Get(cx) {
			return nil
		}
		return Mount(func(ic *InitContext) *probeComp {
			Effect(ic, func(*Cx) func() {
				rec.events = append(rec.events, "eff:parent")
				return func() { rec.events = append(rec.events, "cleanup:parent") }
			})
			return &probeComp{
				name: "parent",
				rec:  rec,
				buildFn: func(*Cx) Element {
					return Mount(func(cic *InitContext) *probeComp {
						Effect(cic, func(*Cx) func() {
							rec.events = append(rec.events, "eff:child")
							return func() { rec.events = append(rec.events, "cleanup:child") }
						})
						return &probeComp{name: "child", rec: rec}
					})
				},
			}
		})
	})
	tree.runRoot(root, false)
	wantMount := []string{"mount:parent", "eff:parent", "mount:child", "eff:child"}
	if !slices.Equal(rec.events, wantMount) {
		t.Fatalf("mount events = %v, want %v", rec.events, wantMount)
	}
	rec.events = nil
	show.Set(false)
	tree.runRoot(root, false)
	wantUnmount := []string{"cleanup:child", "unmount:child", "cleanup:parent", "unmount:parent"}
	if !slices.Equal(rec.events, wantUnmount) {
		t.Fatalf("unmount events = %v, want %v", rec.events, wantUnmount)
	}

	// Unmounted component slot discarded silently (0 OnUnmount).
	discardRec := &lifecycleRecorder{}
	discardNode := tree.arena.alloc()
	discardNode.kind = kindComponent
	discardNode.ensureCold().comp = Mount(func(*InitContext) *probeComp {
		return &probeComp{name: "ghost", rec: discardRec}
	}).createSlot(tree.app)
	st := newPhase1State(tree)
	st.pendingUnmount = append(st.pendingUnmount, discardNode)
	commitReconcileLifecycle(tree, st, tree.baseCx())
	if len(discardRec.events) != 0 {
		t.Fatalf("unmounted discard triggered lifecycle events: %v", discardRec.events)
	}

	// 2. Single-slot multi-element rejection and maxFlowDepth guard.
	gTree := newTreeStore(NewApp())
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		gTree.runRoot(Fragment(Div()), true)
	})
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		gTree.runRoot(Div(&singleSlotGuard{child: Fragment(Div())}), true)
	})
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		gTree.runRoot(Div(GlobalKeyed(NewGlobalKey(), Fragment(Div()))), true)
	})
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		gTree.runRoot(Div(WithID("bad", Fragment(Div()))), true)
	})
	deep := Element(Div())
	for range maxFlowDepth + 1 {
		deep = &branchSlot{thenBranch: true, child: deep}
	}
	expectPanicIs(t, errMaxFlowDepthExceeded, func() {
		gTree.runRoot(deep, true)
	})
}

func TestSubListNotifyNodeSubsOnlyAndAbortRecord(t *testing.T) {
	t.Parallel()
	app := NewApp()
	tree := newTreeStore(app)
	node := tree.arena.alloc()
	ns := &nodeSubscriber{tree: tree, nodeID: node.id, state: computedClean}

	s := NewState(1)
	rec := ns.beginRecord()
	cx := &Cx{app: app, readTarget: rec}
	_ = s.Get(cx)
	ns.commitRecord()

	// Fast path hits when only *nodeSubscriber entries are present inline.
	s.Set(2)
	if ns.state != computedDirty || node.dirty&dirtyReconcile == 0 {
		t.Fatalf("notifyNodeSubsOnly did not mark node dirty: state=%v dirty=%v", ns.state, node.dirty)
	}

	// abortRecord preserves existing deps without flipping state to computedClean.
	_ = ns.beginRecord()
	ns.abortRecord()
	if len(ns.deps) != 1 || ns.state != computedDirty {
		t.Fatalf("abortRecord corrupted subscriber: deps=%d state=%v", len(ns.deps), ns.state)
	}
}

func TestKeyedFragmentWithThemeSwitchAndPostOrderHelpers(t *testing.T) {
	t.Parallel()
	// 1. Keyed(k, Fragment(...)) namespaces children so toggling keys resets stateful components.
	rec := &lifecycleRecorder{}
	useAlt := NewState(false)
	tree := newTreeStore(NewApp())
	root := Func(func(cx *Cx) Element {
		key := "first"
		if useAlt.Get(cx) {
			key = "second"
		}
		return Column(Keyed(key, Fragment(
			Mount(func(*InitContext) *probeComp { return &probeComp{name: key, rec: rec} }),
		)))
	})
	tree.runRoot(root, false)
	useAlt.Set(true)
	tree.runRoot(root, false)
	if !slices.Equal(rec.events, []string{"mount:first", "unmount:first", "mount:second"}) {
		t.Fatalf("keyed fragment events = %v", rec.events)
	}

	// 2. WithTheme switch and removal wake cx.Theme() consumers; WithEnvironment rejects Fragment.
	themeMode := NewState(0)
	var seenFont float32
	t1 := LightTheme()
	t1.FontSize = 15
	t2 := DarkTheme()
	t2.FontSize = 22
	tTree := newTreeStore(NewApp())
	tRoot := Func(func(cx *Cx) Element {
		child := Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name: "reader",
				buildFn: func(lcx *Cx) Element {
					seenFont = lcx.Theme().FontSize
					return Text("t")
				},
			}
		})
		switch themeMode.Get(cx) {
		case 1:
			return WithTheme(t1, child)
		case 2:
			return WithTheme(t2, child)
		default:
			return child
		}
	})
	tTree.runRoot(tRoot, false)
	if seenFont != LightTheme().FontSize {
		t.Fatalf("default font = %v", seenFont)
	}
	themeMode.Set(1)
	tTree.runRoot(tRoot, false)
	if seenFont != 15 {
		t.Fatalf("t1 font = %v, want 15", seenFont)
	}
	themeMode.Set(2)
	tTree.runRoot(tRoot, false)
	if seenFont != 22 {
		t.Fatalf("t2 font = %v, want 22", seenFont)
	}
	themeMode.Set(0)
	tTree.runRoot(tRoot, false)
	if seenFont != LightTheme().FontSize {
		t.Fatalf("restored font = %v", seenFont)
	}
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		tTree.runRoot(WithEnvironment(NewEnvironmentKey(0), 1, Fragment(Div())), true)
	})

	// 3. Verify collectSubtreeSlotsPostOrder and markSubtreeDead helpers.
	var slots []*RenderNode
	collectSubtreeSlotsPostOrder(tTree.rootNode(), &slots)
	if len(slots) != 1 {
		t.Fatalf("collectSubtreeSlotsPostOrder len = %d, want 1", len(slots))
	}
	markSubtreeDead(tTree, tTree.rootNode())
	if tTree.rootNode() != nil {
		t.Fatal("rootNode must be nil after markSubtreeDead")
	}
	tTree.arena.drainPendingFree(nil)

	// 4. Verify MountWith + Computed projection achieves 0-rebuild cutoff on unrelated prop fields.
	type cardProps struct {
		title string
		onTap func()
	}
	titleBuilds := 0
	pState := NewState(0)
	pTree := newTreeStore(NewApp())
	pRoot := Func(func(cx *Cx) Element {
		n := pState.Get(cx)
		return MountWith(cardProps{title: "fixed", onTap: func() { _ = n }}, func(_ *InitContext, props ReadSource[cardProps]) *probeComp {
			title := NewComputed(func(rc ReadContext) string { return props.Get(rc).title })
			return &probeComp{
				name:     "card",
				buildCnt: &titleBuilds,
				buildFn: func(lcx *Cx) Element {
					return Text(title.Get(lcx))
				},
			}
		})
	})
	pTree.runRoot(pRoot, false)
	if titleBuilds != 1 {
		t.Fatalf("initial titleBuilds = %d, want 1", titleBuilds)
	}
	pState.Set(1)
	pTree.runRoot(pRoot, false)
	if titleBuilds != 1 {
		t.Fatalf("unrelated prop change must keep titleBuilds = 1, got %d", titleBuilds)
	}
}

func TestR2FuncClosureRefreshGlobalKeyNoHijackAndPropsType(t *testing.T) {
	t.Parallel()
	// R1-1: Parent rebuild passes a new Func closure capturing a fresh local variable.
	parentState := NewState("first")
	tree := newTreeStore(NewApp())
	parentRoot := Func(func(cx *Cx) Element {
		captured := parentState.Get(cx)
		return Func(func(*Cx) Element {
			return Text(captured)
		})
	})
	tree.runRoot(parentRoot, false)
	if got := tree.rootNode().children[0].children[0].cold.text.content; got != "first" {
		t.Fatalf("initial Func text = %q, want first", got)
	}
	parentState.Set("second")
	tree.runRoot(parentRoot, false)
	if got := tree.rootNode().children[0].children[0].cold.text.content; got != "second" {
		t.Fatalf("updated Func text = %q, want second", got)
	}
	// forceRun=true with a fresh closure also updates the Func body immediately.
	tree.runRoot(Func(func(*Cx) Element { return Text("forced") }), true)
	if got := tree.rootNode().children[0].cold.text.content; got != "forced" {
		t.Fatalf("forced Func text = %q, want forced", got)
	}

	// R1-2: Unkeyed local slot must not hijack a same-kind node carrying GlobalKey (both L->R and R->L).
	gk := NewGlobalKey()
	moveRec := &lifecycleRecorder{}
	swapped := NewState(false)
	gkTree := newTreeStore(NewApp())
	gkRoot := Func(func(cx *Cx) Element {
		mover := Mount(func(*InitContext) *probeComp {
			return &probeComp{name: "mover", rec: moveRec}
		}).GlobalKey(gk)
		placeholder := Mount(func(*InitContext) *probeComp {
			return &probeComp{name: "placeholder"}
		})
		if !swapped.Get(cx) {
			return Row(mover, placeholder)
		}
		return Row(placeholder, mover)
	})
	gkTree.runRoot(gkRoot, false)
	origID := gkTree.globalKeys[scopedGlobalKey{key: gk}]
	swapped.Set(true)
	gkTree.runRoot(gkRoot, false)
	if gkTree.globalKeys[scopedGlobalKey{key: gk}] != origID {
		t.Fatal("local same-kind slot hijacked GlobalKey node on L->R move")
	}
	swapped.Set(false)
	gkTree.runRoot(gkRoot, false)
	if gkTree.globalKeys[scopedGlobalKey{key: gk}] != origID {
		t.Fatal("local same-kind slot hijacked GlobalKey node on R->L move")
	}
	if !slices.Equal(moveRec.events, []string{"mount:mover"}) {
		t.Fatalf("migration events = %v, want [mount:mover]", moveRec.events)
	}

	// R1-2: Wrapping an existing kindDiv GlobalKey node inside another kindDiv preserves instance.
	wrapGK := NewGlobalKey()
	wrapped := NewState(false)
	wTree := newTreeStore(NewApp())
	wRoot := Func(func(cx *Cx) Element {
		inner := Div(Text("x")).GlobalKey(wrapGK)
		if !wrapped.Get(cx) {
			return Div(inner)
		}
		return Div(Div(inner))
	})
	wTree.runRoot(wRoot, false)
	wrapID := wTree.globalKeys[scopedGlobalKey{key: wrapGK}]
	wrapped.Set(true)
	wTree.runRoot(wRoot, false)
	if wTree.globalKeys[scopedGlobalKey{key: wrapGK}] != wrapID {
		t.Fatal("wrapping kindDiv GlobalKey node lost its NodeID")
	}
	wrapped.Set(false)
	wTree.runRoot(wRoot, false)
	if wTree.globalKeys[scopedGlobalKey{key: wrapGK}] != wrapID {
		t.Fatal("unwrapping kindDiv GlobalKey node lost its NodeID")
	}

	// R1-3: MountWith[int, C] replaced by MountWith[string, C] unmounts old and mounts new.
	ptRec := &lifecycleRecorder{}
	useString := NewState(false)
	ptTree := newTreeStore(NewApp())
	ptRoot := Func(func(cx *Cx) Element {
		if !useString.Get(cx) {
			return MountWith(1, func(*InitContext, ReadSource[int]) *probeComp {
				return &probeComp{name: "int", rec: ptRec}
			})
		}
		return MountWith("s", func(*InitContext, ReadSource[string]) *probeComp {
			return &probeComp{name: "string", rec: ptRec}
		})
	})
	ptTree.runRoot(ptRoot, false)
	useString.Set(true)
	ptTree.runRoot(ptRoot, false)
	if !slices.Equal(ptRec.events, []string{"mount:int", "unmount:int", "mount:string"}) {
		t.Fatalf("propsType switch events = %v", ptRec.events)
	}
}

func TestR2EachScopeLexicalOrderEachMapCleanupAndLIFO(t *testing.T) {
	t.Parallel()
	// R1-4: Div(WithScopeID("group", Each(["r"], row -> WithScopeID("inner", Text("x").ID("leaf")))))
	sTree := newTreeStore(NewApp())
	leafRef := NewRef()
	sTree.runRoot(Div(WithScopeID("group", Each([]string{"r"}, func(s string) string { return s }, func(_ *Cx, _ int, _ string) Element {
		return WithScopeID("inner", Text("x").ID("leaf").Ref(leafRef))
	}))), true)
	if got := sTree.ids.pathOf(leafRef.NodeID()); got != "group/r/inner/leaf" {
		t.Fatalf("lexical Each scope path = %q, want group/r/inner/leaf", got)
	}
	// Multi-element Each wrapped in WithScopeID is still rejected at a single-root boundary.
	expectPanicIs(t, errMultiElementInSingleSlot, func() {
		sTree.runRoot(WithScopeID("group", Each([]string{"r"}, func(s string) string { return s }, func(_ *Cx, _ int, _ string) Element {
			return Text("x")
		})), true)
	})

	// R1-7: Deleting children from Column(Each([r1, r2]), B) and Column(A, B) unmounts strictly LIFO.
	lifoRec := &lifecycleRecorder{}
	mkItem := func(name string) Element {
		return Mount(func(*InitContext) *probeComp { return &probeComp{name: name, rec: lifoRec} })
	}
	lTree := newTreeStore(NewApp())
	lTree.runRoot(Column(
		Each([]string{"r1", "r2"}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
			return mkItem(s)
		}),
		mkItem("B"),
	), true)
	lifoRec.events = nil
	lTree.runRoot(Column(), true)
	wantLIFO := []string{"unmount:B", "unmount:r2", "unmount:r1"}
	if !slices.Equal(lifoRec.events, wantLIFO) {
		t.Fatalf("Each+sibling LIFO unmount = %v, want %v", lifoRec.events, wantLIFO)
	}
	lifoRec.events = nil
	lTree.runRoot(Column(mkItem("A"), mkItem("B")), true)
	lifoRec.events = nil
	lTree.runRoot(Column(), true)
	if !slices.Equal(lifoRec.events, []string{"unmount:B", "unmount:A"}) {
		t.Fatalf("plain sibling LIFO unmount = %v, want [unmount:B unmount:A]", lifoRec.events)
	}

	// R1-8: Empty Each never allocates eachMap; removing Each or emptying Div clears eachMap to nil.
	eTree := newTreeStore(NewApp())
	eTree.runRoot(Div(Each([]int{}, func(i int) string { return fmt.Sprintf("%d", i) }, func(_ *Cx, _ int, _ int) Element {
		return Text("x")
	})), true)
	if eTree.rootNode().cold != nil && eTree.rootNode().cold.eachMap != nil {
		t.Fatal("initial empty Each must not allocate eachMap")
	}
	eTree.runRoot(Div(Each([]int{1}, func(i int) string { return fmt.Sprintf("%d", i) }, func(_ *Cx, _ int, _ int) Element {
		return Text("x")
	})), true)
	if eTree.rootNode().cold == nil || len(eTree.rootNode().cold.eachMap) != 1 {
		t.Fatal("non-empty Each must populate eachMap")
	}
	eTree.runRoot(Div(Each([]int{}, func(i int) string { return fmt.Sprintf("%d", i) }, func(_ *Cx, _ int, _ int) Element {
		return Text("x")
	})), true)
	if eTree.rootNode().cold.eachMap != nil {
		t.Fatal("emptying Each must prune eachMap to nil")
	}
	eTree.runRoot(Div(Each([]int{1}, func(i int) string { return fmt.Sprintf("%d", i) }, func(_ *Cx, _ int, _ int) Element {
		return Text("x")
	})), true)
	eTree.runRoot(Div(), true)
	if eTree.rootNode().cold.eachMap != nil {
		t.Fatal("emptying Div with prior Each must clear eachMap to nil")
	}
}

func TestR2EffectBatchNoZombieEnvShadowAndMigratedScopeEffect(t *testing.T) {
	t.Parallel()
	// 1. Same-frame WithEnvironment update + unmount of subscribed Effect with synchronous postHook
	// must NOT re-run the removed component's Effect and must fire postHook at most once.
	envKey := NewEnvironmentKey(1)
	envVal := NewState(10)
	showChild := NewState(true)
	app := NewApp()
	postCalls := 0
	app.postHook = func() {
		postCalls++
		app.drainPost()
	}
	effectRuns := 0
	tree := newTreeStore(app)
	root := Func(func(cx *Cx) Element {
		var child Element
		if showChild.Get(cx) {
			child = Mount(func(ic *InitContext) *probeComp {
				Effect(ic, func(ecx *Cx) func() {
					_ = ReadEnvironment(ecx, envKey)
					effectRuns++
					return nil
				})
				return &probeComp{name: "eff-child"}
			})
		}
		return WithEnvironment(envKey, envVal.Get(cx), Div(child))
	})
	tree.runRoot(root, false)
	if effectRuns != 1 {
		t.Fatalf("initial effectRuns = %d, want 1", effectRuns)
	}
	postCalls = 0
	effectRuns = 0
	app.Batch(func() {
		envVal.Set(20)
		showChild.Set(false)
	})
	tree.runRoot(root, false)
	if effectRuns != 0 {
		t.Fatalf("unmounted Effect zombie-ran %d times", effectRuns)
	}
	if postCalls > 1 {
		t.Fatalf("postHook fired %d times during single runRoot, want <= 1", postCalls)
	}

	// 2. Shadowing an outer/default env key wakes activated Effect inside subtree.
	shadowApp := NewApp()
	shadowEnv := NewEnvironmentKey(5)
	shadowAdded := NewState(false)
	shadowVals := []int{}
	sTree := newTreeStore(shadowApp)
	sRoot := Func(func(cx *Cx) Element {
		inner := Mount(func(ic *InitContext) *probeComp {
			Effect(ic, func(ecx *Cx) func() {
				shadowVals = append(shadowVals, ReadEnvironment(ecx, shadowEnv))
				return nil
			})
			return &probeComp{name: "shadow-eff"}
		})
		if shadowAdded.Get(cx) {
			return WithEnvironment(shadowEnv, 88, inner)
		}
		return inner
	})
	sTree.runRoot(sRoot, false)
	shadowApp.drainPost()
	shadowAdded.Set(true)
	sTree.runRoot(sRoot, false)
	shadowApp.drainPost()
	if !slices.Equal(shadowVals, []int{5, 88}) {
		t.Fatalf("shadowed Effect values = %v, want [5 88]", shadowVals)
	}

	// 3. Effect that reads env then panics retains readsScope across recovery and re-runs
	// on true cross-parent GlobalKey migration (both direct and via parentMigrated),
	// while an unrelated activated Effect that never reads scope does NOT re-run.
	runMigratedScopeCase := func(t *testing.T, wrapOuter bool) {
		t.Helper()
		migApp := NewApp()
		migKey := NewEnvironmentKey(100)
		gk := NewGlobalKey()
		onRight := NewState(false)
		shouldPanic := true
		scopedVals := []int{}
		plainRuns := 0
		mTree := newTreeStore(migApp)
		mRoot := Func(func(cx *Cx) Element {
			var mover Element = Mount(func(ic *InitContext) *probeComp {
				Effect(ic, func(*Cx) func() {
					plainRuns++
					return nil
				})
				Effect(ic, func(ecx *Cx) func() {
					v := ReadEnvironment(ecx, migKey)
					if shouldPanic {
						shouldPanic = false
						panic("transient-effect-boom")
					}
					scopedVals = append(scopedVals, v)
					return nil
				})
				return &probeComp{name: "mig-eff"}
			})
			if wrapOuter {
				mover = Div(mover).GlobalKey(gk)
			} else {
				mover = mover.(Mounted[*probeComp]).GlobalKey(gk)
			}
			if !onRight.Get(cx) {
				return Row(WithEnvironment(migKey, 10, Div(mover)), WithEnvironment(migKey, 20, Div()))
			}
			return Row(WithEnvironment(migKey, 10, Div()), WithEnvironment(migKey, 20, Div(mover)))
		})
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("expected initial Effect panic")
				}
			}()
			mTree.runRoot(mRoot, false)
		}()
		migApp.drainPost()
		plainRunsBefore := plainRuns
		onRight.Set(true)
		mTree.runRoot(mRoot, false)
		migApp.drainPost()
		if !slices.Equal(scopedVals, []int{20}) {
			t.Fatalf("wrapOuter=%v migrated Effect after panic saw %v, want [20]", wrapOuter, scopedVals)
		}
		if plainRuns != plainRunsBefore {
			t.Fatalf("wrapOuter=%v non-scope Effect ran on GlobalKey migration: before=%d after=%d", wrapOuter, plainRunsBefore, plainRuns)
		}
	}
	runMigratedScopeCase(t, false)
	runMigratedScopeCase(t, true)
}

func TestR2WhenAndIfElseControlFlowRegression(t *testing.T) {
	t.Parallel()
	show := NewState(false)
	branch := NewState(true)
	rec := &lifecycleRecorder{}
	tree := newTreeStore(NewApp())
	root := Func(func(cx *Cx) Element {
		s := show.Get(cx)
		b := branch.Get(cx)
		return Column(
			When(s, Text("when")),
			WhenFunc(s, func() Element { return Text("when-func") }),
			IfElse(b,
				Mount(func(*InitContext) *probeComp { return &probeComp{name: "then", rec: rec} }),
				Mount(func(*InitContext) *probeComp { return &probeComp{name: "else", rec: rec} }),
			),
			IfElseFunc(b,
				func() Element { return Text("then-fn") },
				func() Element { return Text("else-fn") },
			),
			Div().Key("stable"),
			Div(),
		)
	})
	tree.runRoot(root, false)
	children := tree.rootNode().children[0].children
	sibID := children[len(children)-2].id
	unkeyedID := children[len(children)-1].id
	if !slices.Equal(rec.events, []string{"mount:then"}) {
		t.Fatalf("initial events = %v", rec.events)
	}

	show.Set(true)
	tree.runRoot(root, false)
	children = tree.rootNode().children[0].children
	if children[len(children)-2].id != sibID || children[len(children)-1].id != unkeyedID {
		t.Fatal("When toggle shifted sibling identity")
	}

	branch.Set(false)
	tree.runRoot(root, false)
	children = tree.rootNode().children[0].children
	if children[len(children)-2].id != sibID || children[len(children)-1].id != unkeyedID {
		t.Fatal("IfElse toggle shifted sibling identity")
	}
	if !slices.Equal(rec.events, []string{"mount:then", "unmount:then", "mount:else"}) {
		t.Fatalf("branch switch events = %v", rec.events)
	}
}

func TestR3ScopeCountersInitDisposeAndEffectPruning(t *testing.T) {
	t.Parallel()
	// R2-1: WithScopeID over Fragment shares one continuous anonymous counter per scope namespace.
	t.Run("scope_fragment_shared_counters", func(t *testing.T) {
		t.Parallel()
		tree := newTreeStore(NewApp())
		rText0, rText1 := NewRef(), NewRef()
		tree.runRoot(Column(WithScopeID("s", Fragment(
			Text("a").Ref(rText0),
			Text("b").Ref(rText1),
		))), true)
		if tree.ids.pathOf(rText0.NodeID()) != "s/~text[0]" || tree.ids.pathOf(rText1.NodeID()) != "s/~text[1]" {
			t.Fatalf("WithScopeID(Fragment(Text, Text)) paths = %q, %q",
				tree.ids.pathOf(rText0.NodeID()), tree.ids.pathOf(rText1.NodeID()))
		}

		rDiv0, rDiv1, rChild0, rChild1 := NewRef(), NewRef(), NewRef(), NewRef()
		tree.runRoot(Column(WithScopeID("s", Fragment(
			Div(Text("a").Ref(rChild0)).Ref(rDiv0),
			Div(Text("b").Ref(rChild1)).Ref(rDiv1),
		))), true)
		if tree.ids.pathOf(rDiv0.NodeID()) != "s/~div[0]" || tree.ids.pathOf(rDiv1.NodeID()) != "s/~div[1]" ||
			tree.ids.pathOf(rChild0.NodeID()) != "s/~text[0]" || tree.ids.pathOf(rChild1.NodeID()) != "s/~text[1]" {
			t.Fatalf("nested fragment paths = %q %q %q %q",
				tree.ids.pathOf(rDiv0.NodeID()), tree.ids.pathOf(rDiv1.NodeID()),
				tree.ids.pathOf(rChild0.NodeID()), tree.ids.pathOf(rChild1.NodeID()))
		}
	})

	// R2-2: Effect registered on InitContext is phase-guarded during both init and first Build.
	t.Run("init_effect_dispose_phase_guard", func(t *testing.T) {
		t.Parallel()
		tree := newTreeStore(NewApp())
		expectLifecyclePhasePanic(t, func() {
			tree.runRoot(Mount(func(ic *InitContext) *probeComp {
				h := Effect(ic, func(*Cx) func() { return nil })
				h.Dispose()
				return &probeComp{name: "bad-init"}
			}), true)
		})

		buildTree := newTreeStore(NewApp())
		expectLifecyclePhasePanic(t, func() {
			buildTree.runRoot(Mount(func(ic *InitContext) *probeComp {
				h := Effect(ic, func(*Cx) func() { return nil })
				return &probeComp{
					name: "bad-build",
					buildFn: func(*Cx) Element {
						h.Dispose()
						return Text("x")
					},
				}
			}), true)
		})
	})

	// R2-P2-2: Dynamic Effect Dispose removes from slot.effects in order, clears closure/scope/env,
	// preserves app phase guard, and handles OnMount disposing another init Effect and self-Dispose.
	t.Run("effect_dispose_prunes_and_clears", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		tree := newTreeStore(app)
		order := []string{}
		var compSlot *componentSlot
		var selfHandle EffectHandle
		var initKilledRuns int
		selfCleanups := 0
		var mountCx *Cx

		show := NewState(true)
		root := Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return nil
			}
			return Mount(func(ic *InitContext) *probeComp {
				killed := Effect(ic, func(*Cx) func() {
					initKilledRuns++
					return nil
				})
				Effect(ic, func(*Cx) func() {
					order = append(order, "init-1")
					return func() { order = append(order, "cleanup:init-1") }
				})
				Effect(ic, func(*Cx) func() {
					order = append(order, "init-2")
					return func() { order = append(order, "cleanup:init-2") }
				})
				return &probeComp{
					name: "host",
					mountFn: func(mcx *Cx) {
						mountCx = mcx
						compSlot = mcx.scope.(*componentSlot)
						killed.Dispose()
					},
				}
			})
		})
		tree.runRoot(root, false)
		if initKilledRuns != 0 {
			t.Fatalf("init Effect disposed in OnMount ran %d times", initKilledRuns)
		}
		if compSlot == nil || len(compSlot.effects) != 2 {
			t.Fatalf("expected 2 remaining init effects, got %+v", compSlot)
		}

		// Register and dispose dynamic effects repeatedly; slot.effects stays bounded.
		for range 5 {
			h := Effect(mountCx, func(*Cx) func() { return nil })
			h.Dispose()
		}
		if len(compSlot.effects) != 2 {
			t.Fatalf("disposed dynamic effects leaked in slot.effects: len=%d", len(compSlot.effects))
		}

		// Self-disposing Effect clears fn/scope/env, runs returned cleanup once, and retains app guard.
		selfHandle = Effect(mountCx, func(*Cx) func() {
			selfHandle.Dispose()
			return func() { selfCleanups++ }
		})
		app.drainPost()
		if selfCleanups != 1 {
			t.Fatalf("self-disposed cleanup ran %d times, want 1", selfCleanups)
		}
		if len(compSlot.effects) != 2 {
			t.Fatalf("self-disposed effect not pruned: len=%d", len(compSlot.effects))
		}
		if selfHandle.node.fn != nil || selfHandle.node.scope != nil || selfHandle.node.env != nil {
			t.Fatal("self-disposed effect retained fn/scope/env references")
		}
		app.withPhase(phaseBuild, func() {
			expectLifecyclePhasePanic(t, func() { selfHandle.Dispose() })
		})

		// Remaining init effects unmount in strict LIFO order.
		order = nil
		show.Set(false)
		tree.runRoot(root, false)
		if !slices.Equal(order, []string{"cleanup:init-2", "cleanup:init-1"}) {
			t.Fatalf("LIFO cleanup order = %v, want [cleanup:init-2 cleanup:init-1]", order)
		}
	})
}
