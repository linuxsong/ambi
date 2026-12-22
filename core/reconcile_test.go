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
	if !tree.globalKeys[gk1].Valid() {
		t.Fatal("gk1 should be registered")
	}
	tree.runRoot(Div(Div().GlobalKey(gk2)), true)
	if _, ok := tree.globalKeys[gk1]; ok {
		t.Fatal("old gk1 must be cleared on overwrite")
	}
	if !tree.globalKeys[gk2].Valid() {
		t.Fatal("new gk2 should be registered")
	}
	tree.runRoot(Div(Div()), true)
	if _, ok := tree.globalKeys[gk2]; ok {
		t.Fatal("gk2 must be cleared on removal")
	}

	// 2. Replacing GlobalKey with a different node kind unmounts the old instance.
	rec := &lifecycleRecorder{}
	gkSwap := NewGlobalKey()
	tree.runRoot(Div(Mount(func(*InitContext) *probeComp {
		return &probeComp{name: "old", rec: rec}
	}).GlobalKey(gkSwap)), true)
	oldID := tree.globalKeys[gkSwap]
	tree.runRoot(Div(Text("new").GlobalKey(gkSwap)), true)
	if tree.globalKeys[gkSwap] == oldID {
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
	origID := mTree.globalKeys[gkMove]
	onLeft.Set(false)
	mTree.runRoot(rootEl, false)
	if mTree.globalKeys[gkMove] != origID {
		t.Fatal("Left->Right migration changed NodeID")
	}
	onLeft.Set(true)
	mTree.runRoot(rootEl, false)
	if mTree.globalKeys[gkMove] != origID {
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
						return Div(Func(func(*Cx) Element { return Div().GlobalKey(gk) }))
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
		zID := tree.globalKeys[gk2]
		rec.events = nil

		rescued.Set(true)
		tree.runRoot(root, false)
		if tree.globalKeys[gk2] != zID {
			t.Fatal("rescued deep node Z lost its NodeID")
		}
		if _, ok := tree.globalKeys[gk1]; ok {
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
	}).createSlot()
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
