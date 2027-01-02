package core

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func testRGB(r, g, b float32) Color {
	return Color{r: r, g: g, b: b, a: 1}
}

func testRGBA(r, g, b, a float32) Color {
	return Color{r: r, g: g, b: b, a: a}
}

func approxFloat32(a, b, eps float32) bool {
	return float32(math.Abs(float64(a-b))) <= eps
}

func approxColor(a, b ResolvedColor) bool {
	const eps = 1e-4
	return approxFloat32(a.R, b.R, eps) &&
		approxFloat32(a.G, b.G, eps) &&
		approxFloat32(a.B, b.B, eps) &&
		approxFloat32(a.A, b.A, eps)
}

func resolveNodeByRef(hc *headlessCore, ref *Ref) *RenderNode {
	if hc == nil || ref == nil {
		return nil
	}
	t := hc.liveTree()
	if t == nil {
		return nil
	}
	return t.arena.resolve(t.refs[ref])
}

// #1: TestStyleTxZeroDeltaCommit covers publishScratch.reset, PONR commitFramePublish,
// commitSemanticsExport 3-arm write set, finalizePresentedStyleTx, stageEmptyFrameClear/
// publishEmptyFrameClear (incl. p.paths != nil), and direct white-box clearEmptyFrame.
func TestStyleTxZeroDeltaCommit(t *testing.T) {
	t.Parallel()

	t.Run("non_nil_skipPaint_semStageNone_skipRevOnly_full_and_hover_delay_paintBindings", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		useDelay := NewState(false)
		staticColor := NewState(testRGB(0.2, 0.3, 0.4))
		boxRef := NewRef()
		pbRef := NewRef()
		delayRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			col := staticColor.Get(cx)
			delayBg := testRGB(0.1, 0.2, 0.3)
			if useDelay.Get(cx) {
				delayBg = testRGB(0.9, 0.1, 0.1)
			}
			return Column(
				// Hover same color + transition => zero-delta commit on hover.
				Div().Ref(boxRef).ID("hover-box").Style(
					NewStyle().Width(60).Height(30).
						Background(testRGB(0.2, 0.5, 0.8)).
						Transition(200*time.Millisecond).
						Hover(NewStyle().Background(testRGB(0.2, 0.5, 0.8)).Build()).
						Build(),
				),
				// Pure Delay transition.
				Div().Ref(delayRef).ID("delay-box").Style(
					NewStyle().Width(40).Height(20).
						Background(delayBg).
						Transition(100*time.Millisecond).
						Delay(80*time.Millisecond).
						Build(),
				),
				// Static PaintBindings (zero delta).
				Div().Ref(pbRef).ID("pb-box").Style(
					NewStyle().Width(40).Height(20).Build(),
				).Paint(PaintBindings{
					Background: staticColor,
				}),
				Text("label").Style(NewStyle().TextColor(col).Build()),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		tree := pipe.tree

		// Verify steady-state semStageSkipRevOnly path: trigger an ID-rev bump without sem dirty.
		paintsBefore := hc.Counters().Paints
		tree.ids.dirty = true
		hc.Frame()
		assertVerifyClean(t, hc)
		if tree.sem.lastIDRev != tree.ids.rev {
			t.Fatalf("sem.lastIDRev = %d, want %d after semStageSkipRevOnly", tree.sem.lastIDRev, tree.ids.rev)
		}
		if hc.Counters().Paints != paintsBefore {
			t.Fatalf("ID-only steady frame should not repaint: %d -> %d", paintsBefore, hc.Counters().Paints)
		}

		// Dirty under skipPaint: semStageNone must NOT clear t.sem.dirty.
		tick.Set(1)
		tree.sem.dirty = true
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if !tree.sem.dirty {
			t.Fatal("dirty under skipPaint must leave t.sem.dirty=true (semStageNone)")
		}
		if !tree.presented.pendingSync {
			t.Fatal("skipPaint must arm durable pendingSync")
		}
		// Next visible frame flushes Full export and resets scratch cleanly.
		hc.Frame()
		assertVerifyClean(t, hc)
		if tree.sem.dirty {
			t.Fatal("visible frame after skipPaint must clear t.sem.dirty")
		}
		if tree.presented.pendingSync {
			t.Fatal("visible frame must clear pendingSync")
		}

		// Hover same color commits cleanly with no active anim channels.
		box := resolveNodeByRef(hc, boxRef)
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PositionX: box.bounds.X + 10,
			PositionY: box.bounds.Y + 10,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if box.cold != nil && box.cold.anim != nil {
			t.Fatalf("hover same color should not start transition anim: %+v", box.cold.anim)
		}

		// Trigger pure Delay transition: during delay window color remains old value and commits cleanly.
		useDelay.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		dNode := resolveNodeByRef(hc, delayRef)
		if dNode.cold == nil || dNode.cold.dynStyle == nil {
			t.Fatal("delay node missing dynStyle")
		}
		if !approxColor(dNode.cold.dynStyle.resolved.bg, testRGB(0.1, 0.2, 0.3).Resolve(LightTheme())) {
			t.Fatalf("during delay, bg = %+v, want initial color", dNode.cold.dynStyle.resolved.bg)
		}
		hc.Advance(130 * time.Millisecond)
		assertVerifyClean(t, hc)
		midBg := dNode.cold.dynStyle.resolved.bg
		if midBg.R <= 0.15 || midBg.R >= 0.85 {
			t.Fatalf("expected mid-transition R in (0.15, 0.85), got %v", midBg.R)
		}
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		if !approxColor(dNode.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
			t.Fatalf("after transition settle, bg = %+v, want target", dNode.cold.dynStyle.resolved.bg)
		}
	})

	t.Run("nil_root_paths_endFrame_theme_sync_and_direct_clearEmptyFrame", func(t *testing.T) {
		t.Parallel()
		showRoot := NewState(true)
		hc := newTestCore(t, Func(func(cx *Cx) Element {
			if !showRoot.Get(cx) {
				return nil
			}
			return Canvas(func(p *Painter) {
				pb := NewPath()
				pb.MoveTo(0, 0)
				pb.LineTo(20, 0)
				pb.LineTo(20, 20)
				pb.Close()
				p.FillPath(pb, testRGB(0.3, 0.5, 0.7))
			}).Style(NewStyle().Width(40).Height(40).Build())
		}), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		if pipe.paths == nil {
			t.Fatal("expected Canvas path draw to initialize pipe.paths")
		}
		pathsFrameBefore := pipe.paths.frame

		// Switch theme to Dark and switch root -> true nil root in the same turn.
		_ = showRoot
		app := hc.App().(*App)
		app.SetTheme(DarkTheme())
		pipe.rootEl = nil
		pipe.tree.rootSub.state = computedDirty
		hc.Frame()
		assertVerifyClean(t, hc)

		if pipe.paths.frame != pathsFrameBefore+1 {
			t.Fatalf("publishEmptyFrameClear must advance pipe.paths.frame: %d -> %d", pathsFrameBefore, pipe.paths.frame)
		}
		if pipe.tree.presented.appTheme != app.Theme() || *pipe.tree.presented.appTheme != *DarkTheme() {
			t.Fatalf("empty root must sync presented.appTheme to DarkTheme")
		}
		if pipe.render.hasPresented {
			t.Fatal("empty root must set hasPresented=false")
		}

		// Direct white-box call to clearEmptyFrame (second empty clear with changed theme).
		paintsBefore := pipe.counters.Paints
		pipe.clearEmptyFrame(LightTheme(), 320, 200, 1)
		if pipe.counters.Paints != paintsBefore+1 {
			t.Fatalf("direct clearEmptyFrame with changed clear color must increment Paints: %d -> %d", paintsBefore, pipe.counters.Paints)
		}
	})
}

// #2: TestStylePresentedOpacityAndScaleZeroFadeIn verifies flagStylePresented gating:
// Opacity(0)->1 fade-in, ScaleEffect(0)->1 pop-in, offscreen non-hidden transition,
// and Hidden(true)->false first-frame snap.
func TestStylePresentedOpacityAndScaleZeroFadeIn(t *testing.T) {
	t.Parallel()

	t.Run("opacity_zero_and_scale_zero_are_presented_and_transition", func(t *testing.T) {
		t.Parallel()
		revealed := NewState(false)
		opRef := NewRef()
		scRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			op := float32(0)
			sc := float32(0)
			if revealed.Get(cx) {
				op = 1
				sc = 1
			}
			return Column(
				Div().Ref(opRef).Style(
					NewStyle().Width(40).Height(40).
						Opacity(op).
						Transition(200*time.Millisecond).Ease(Linear).
						Build(),
				),
				Div().Ref(scRef).Style(
					NewStyle().Width(40).Height(40).
						ScaleEffect(sc).
						Transition(200*time.Millisecond).Ease(Linear).
						Build(),
				),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		opNode := resolveNodeByRef(hc, opRef)
		scNode := resolveNodeByRef(hc, scRef)
		if opNode.flags&flagStylePresented == 0 || scNode.flags&flagStylePresented == 0 {
			t.Fatalf("Opacity(0)/ScaleEffect(0) non-hidden nodes must have flagStylePresented set: op=%v sc=%v",
				opNode.flags&flagStylePresented != 0, scNode.flags&flagStylePresented != 0)
		}

		revealed.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		if !approxFloat32(opNode.opacity, 0.5, 0.05) {
			t.Fatalf("Opacity(0)->1 halfway opacity = %v, want ~0.5", opNode.opacity)
		}
		gotScale, _, _ := nodeVisualEffect(scNode)
		if !approxFloat32(gotScale, 0.5, 0.05) {
			t.Fatalf("ScaleEffect(0)->1 halfway scale = %v, want ~0.5", gotScale)
		}

		hc.Advance(120 * time.Millisecond)
		assertVerifyClean(t, hc)
		if !approxFloat32(opNode.opacity, 1, 1e-4) {
			t.Fatalf("settled opacity = %v, want 1", opNode.opacity)
		}
		gotScale, _, _ = nodeVisualEffect(scNode)
		if !approxFloat32(gotScale, 1, 1e-4) {
			t.Fatalf("settled scale = %v, want 1", gotScale)
		}
	})

	t.Run("offscreen_non_hidden_scroll_in_transitions_and_hidden_to_visible_snaps", func(t *testing.T) {
		t.Parallel()
		hidden := NewState(true)
		bgToggle := NewState(false)
		hidRef := NewRef()
		offRef := NewRef()
		ctrl := NewScrollController()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			c := testRGB(0.1, 0.1, 0.9)
			if bgToggle.Get(cx) {
				c = testRGB(0.9, 0.1, 0.1)
			}
			return Column(
				Div().Ref(hidRef).Style(
					NewStyle().Width(40).Height(40).
						Hidden(hidden.Get(cx)).
						Background(c).
						Transition(200*time.Millisecond).Ease(Linear).
						Build(),
				),
				ScrollView(ScrollViewSpec{
					Controller: ctrl,
					Child: Column(
						Div().Style(NewStyle().Width(100).Height(400).Build()),
						Div().Ref(offRef).Style(
							NewStyle().Width(40).Height(40).
								Background(c).
								Transition(200*time.Millisecond).Ease(Linear).
								Build(),
						),
					),
				}).Style(NewStyle().Width(120).Height(80).Build()),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hidNode := resolveNodeByRef(hc, hidRef)
		offNode := resolveNodeByRef(hc, offRef)
		if hidNode.flags&flagStylePresented != 0 {
			t.Fatal("Hidden(true) node must NOT have flagStylePresented")
		}
		if offNode.flags&flagStylePresented == 0 {
			t.Fatal("offscreen non-hidden node must have flagStylePresented")
		}

		// Unhide + change bg on the same frame: hidden node snaps, offscreen non-hidden node transitions.
		hidden.Set(false)
		bgToggle.Set(true)
		ctrl.ScrollTo(hc.liveTree().baseCx(), Point{X: 0, Y: 380}, ScrollOptions{})
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		if !approxColor(hidNode.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
			t.Fatalf("Hidden(true)->false must snap immediately to target color, got %+v", hidNode.cold.dynStyle.resolved.bg)
		}
		if !approxFloat32(offNode.cold.dynStyle.resolved.bg.R, 0.5, 0.05) {
			t.Fatalf("offscreen non-hidden node should transition smoothly, R=%v want ~0.5", offNode.cold.dynStyle.resolved.bg.R)
		}
	})
}

// #3: TestStyleTxSkipPaintOracleCleanAndCrossThemeShell verifies durable pendingSync,
// clean-sibling zero-write to prevMap under skipPaint, B.4 running before B.5 unmount,
// theme shell cleanup/re-mount dep rebuild, and panic rollback keeping pendingSync=true.
func TestStyleTxSkipPaintOracleCleanAndCrossThemeShell(t *testing.T) {
	t.Parallel()

	t.Run("skipPaint_clean_sibling_zero_prevMap_durable_pendingSync_and_B4_before_B5", func(t *testing.T) {
		t.Parallel()
		sibBColor := NewState(testRGB(0.2, 0.2, 0.8))
		useThemeShell := NewState(true)
		addChild := NewState(false)
		ovAOpen := NewState(true)
		ovBOpen := NewState(true)
		ovHostColor := NewState(testRGB(0.9, 0.1, 0.1))

		sibARef := NewRef()
		sibBRef := NewRef()
		ovAContentRef := NewRef()
		ovBContentRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			var themeWrapped Element = Div().Ref(sibARef).Style(
				NewStyle().Width(40).Height(20).Background(ColorAccent).Build(),
			)
			if useThemeShell.Get(cx) {
				themeWrapped = WithTheme(DarkTheme(), themeWrapped)
			}
			var extra Element
			if addChild.Get(cx) {
				extra = Div().Style(NewStyle().Width(20).Height(20).Background(testRGB(0.1, 0.8, 0.2)).Build())
			}
			var ovA Element
			if ovAOpen.Get(cx) {
				ovA = Overlay(OverlaySpec{
					Content: func(*Cx) Element {
						return Div().Ref(ovAContentRef).Style(NewStyle().Width(30).Height(20).Build())
					},
				})
			}
			var ovBContent func(*Cx) Element
			if ovBOpen.Get(cx) {
				ovBContent = func(*Cx) Element {
					return Div().Ref(ovBContentRef).Style(NewStyle().Width(30).Height(20).Build())
				}
			}
			ovB := Overlay(OverlaySpec{Content: ovBContent})
			return Column(
				themeWrapped,
				Div().Ref(sibBRef).Style(NewStyle().Width(40).Height(20).Background(sibBColor.Get(cx)).Build()),
				extra,
				Div(ovA).Style(NewStyle().TextColor(ovHostColor.Get(cx)).Build()),
				ovB,
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		tree := pipe.tree
		sibA := resolveNodeByRef(hc, sibARef)
		ovBContent := resolveNodeByRef(hc, ovBContentRef)
		if ovBContent == nil || ovBContent.flags&flagStylePresented == 0 {
			t.Fatal("active overlay B content must have flagStylePresented=1 before hide")
		}
		ovBContentID := ovBContent.id

		// Execute skipPaint=true frame mutating sibling B only first: clean sibling A must NOT be written into prevMap.
		sibBColor.Set(testRGB(0.8, 0.2, 0.2))
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if _, dirtyA := tree.presented.prevMap[sibA.id]; dirtyA {
			t.Fatal("clean sibling A must not be recorded in prevMap when only sibling B changed under skipPaint")
		}
		if _, dirtyB := tree.presented.prevMap[resolveNodeByRef(hc, sibBRef).id]; !dirtyB {
			t.Fatal("mutated sibling B must be recorded in prevMap under skipPaint")
		}
		if !tree.presented.pendingSync {
			t.Fatal("skipPaint frame must set pendingSync=true")
		}

		// Continue mutating under skipPaint: add node, change app theme, remove WithTheme(Dark) leaving shell,
		// change active overlay A host text color, and deactivate overlay B.
		app := hc.App().(*App)
		app.SetTheme(DarkTheme())
		useThemeShell.Set(false)
		addChild.Set(true)
		ovHostColor.Set(testRGB(0.1, 0.9, 0.1))
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		if !tree.presented.pendingSync {
			t.Fatal("pendingSync must remain true under skipPaint")
		}
		// Deactivate ovB on the visible recovery frame while durable pendingSync==true so
		// B.4 clearSubtreePresented clears flagStylePresented strictly before B.5 unmount.

		// Now run visible frame, but inject raw panic at beforePublishStep(3) to prove durable pendingSync
		// survives rollback and prevMap/theme shells are restored cleanly.
		prevMapLenBeforePanic := len(tree.presented.prevMap)
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("injected pre-PONR panic at step 3")
			}
		}
		panicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected injected panic at step 3")
		}
		if !tree.presented.pendingSync {
			t.Fatal("durable pendingSync MUST remain true after pre-PONR rollback")
		}
		if len(tree.presented.prevMap) != prevMapLenBeforePanic {
			t.Fatalf("prevMap len after rollback = %d, want %d", len(tree.presented.prevMap), prevMapLenBeforePanic)
		}

		// Next visible frame succeeds cleanly: deactivate ovB eagerly marks detached children dead
		// while B.4 syncs live tree presented state and clears durable pendingSync.
		ovBOpen.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)
		if tree.arena.resolve(ovBContentID) != nil {
			t.Fatal("deactivated overlay child must be eagerly unmounted and released from arena")
		}
		if tree.presented.pendingSync {
			t.Fatal("visible frame must clear pendingSync")
		}
		if len(tree.presented.prevMap) != 0 {
			t.Fatalf("visible frame must clear prevMap, got len=%d", len(tree.presented.prevMap))
		}
		if tree.presented.appTheme != app.Theme() || *tree.presented.appTheme != *DarkTheme() {
			t.Fatal("presented.appTheme must sync to DarkTheme")
		}
		var checkNoNilOverrideShell func(n *RenderNode)
		checkNoNilOverrideShell = func(n *RenderNode) {
			if n == nil {
				return
			}
			if n.cold != nil && n.cold.theme != nil && n.cold.theme.override == nil {
				t.Fatalf("stale theme shell with override==nil remained on node %d", n.id)
			}
			for _, ch := range n.children {
				checkNoNilOverrideShell(ch)
			}
		}
		checkNoNilOverrideShell(tree.rootNode())

		// Re-attaching WithTheme(DarkTheme()) after shell release rebuilds theme dep cleanly.
		useThemeShell.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
	})

	t.Run("parent_static_text_color_override_blocks_grandparent_penetration", func(t *testing.T) {
		t.Parallel()
		grandColor := NewState(testRGB(0.9, 0.1, 0.1))
		midColor := NewState(testRGB(0.1, 0.1, 0.9))
		addTrans := NewState(false)
		leafRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sb := NewStyle().Width(40).Height(20)
			if addTrans.Get(cx) {
				sb.TextColor(testRGB(0.1, 0.9, 0.1)).Transition(200 * time.Millisecond).Ease(Linear)
			}
			return Div(
				Div(
					Div(Text("leaf")).Ref(leafRef).Style(sb.Build()),
				).Style(NewStyle().TextColor(midColor.Get(cx)).Build()),
			).Style(NewStyle().TextColor(grandColor.Get(cx)).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Change grandparent color AND mid color, and add transition on leaf:
		// leaf's old inherited color MUST be mid's old color (Blue), NOT grandparent's (Red).
		grandColor.Set(testRGB(0.5, 0.5, 0.5))
		midColor.Set(testRGB(0.8, 0.8, 0.1))
		addTrans.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		leaf := resolveNodeByRef(hc, leafRef)
		// Halfway from Blue (0.1, 0.1, 0.9) to Green (0.1, 0.9, 0.1) => (0.1, 0.5, 0.5).
		got := leaf.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.1, 0.05) || !approxFloat32(got.G, 0.5, 0.05) || !approxFloat32(got.B, 0.5, 0.05) {
			t.Fatalf("leaf text transition = %+v, want halfway from Blue to Green (0.1, 0.5, 0.5)", got)
		}
	})
}

// #4: TestStyleTxRawPanicPublishLayerRollbackAndAtomicity verifies Plan-A ADR-127:20
// Layer-2 PONR 2PC atomicity: front Scene/Paints/hasPresented/Canvas/ids/sem/bindings/
// zero-value TextFieldState/cross-App validation/styleTx/presented/overlayPublishTx/t.anim
// stay uncorrupted on pre-PONR raw panics, !s.staged guard preserves all 7 idIndex maps,
// direct staging functions perform zero live mutations, and helper wrappers work cleanly.
func TestStyleTxRawPanicPublishLayerRollbackAndAtomicity(t *testing.T) {
	t.Parallel()

	t.Run("pre_PONR_panics_at_steps_1_to_4_preserve_layer2_published_surface_and_converge", func(t *testing.T) {
		t.Parallel()
		for _, failStep := range []int{1, 2, 3, 4} {
			step := failStep
			t.Run("step_"+string(rune('0'+step)), func(t *testing.T) {
				t.Parallel()
				ver := NewState(0)
				ovOpen := NewState(true)
				targetRef := NewRef()
				hostRef := NewRef()
				tfState := NewTextFieldState("hello")
				var zeroTF TextFieldState
				scrollCtrl := NewScrollController()
				var ovAnim Animated[float32]

				hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
					v := ver.Get(cx)
					bg := testRGB(0.2, 0.3, 0.4)
					explicitID := "node-v0"
					if v > 0 {
						bg = testRGB(0.8, 0.1, 0.2)
						explicitID = "node-v1"
					}
					var ovContent func(*Cx) Element
					if ovOpen.Get(cx) {
						ovContent = func(ocx *Cx) Element {
							ovAnim.AnimateTo(ocx, 1, Timing{}.Duration(200*time.Millisecond))
							_ = ovAnim.Value(ocx)
							return Div().ID("ov-content").Style(NewStyle().Width(50).Height(30).Build())
						}
					}
					ov := Overlay(OverlaySpec{Content: ovContent})
					var extraTF Element
					if v > 0 {
						extraTF = EditableText(EditableTextSpec{State: &zeroTF}).Style(NewStyle().Width(60).Height(20).Build())
					}
					return Column(
						WithSemantics(
							NewSemantics().Role(RoleListBox).ActiveDescendant(targetRef).Build(),
							Div().Ref(hostRef).ID(explicitID).Style(
								NewStyle().Width(80).Height(30).Background(bg).Transition(200*time.Millisecond).Build(),
							),
						),
						Div(Text("item")).Ref(targetRef).Style(NewStyle().Width(40).Height(20).Build()),
						EditableText(EditableTextSpec{State: tfState}).Style(NewStyle().Width(60).Height(20).Build()),
						extraTF,
						ScrollView(ScrollViewSpec{
							Controller: scrollCtrl,
							Child:      Div().Style(NewStyle().Width(100).Height(200).Build()),
						}).Style(NewStyle().Width(100).Height(60).Build()),
						ov,
					)
				}), true)
				hc.Settle()
				assertVerifyClean(t, hc)

				pipe := hc.pipeline()
				tree := pipe.tree
				paintsBefore := pipe.counters.Paints
				hasPresentedBefore := pipe.render.hasPresented
				frontSceneBefore := pipe.render.presentedScene()
				idRevBefore := tree.ids.rev
				semTreeBefore := tree.sem.tree
				animReconcileBefore := len(tree.anim.reconcileIDs)
				animTransitionBefore := len(tree.anim.transitionIDs)
				presentedThemeBefore := tree.presented.appTheme
				zeroTFBefore := zeroTF

				ver.Set(1)
				ovOpen.Set(false)
				pipe.beforePublishStepHook = func(s int) {
					if s == step {
						panic("pre-PONR raw panic")
					}
				}
				didPanic := false
				func() {
					defer func() {
						if r := recover(); r != nil {
							didPanic = true
						}
					}()
					hc.Frame()
				}()
				pipe.beforePublishStepHook = nil
				if !didPanic {
					t.Fatalf("step %d: expected pre-PONR panic", step)
				}

				// Assert Layer-2 published surface is completely untouched.
				if pipe.counters.Paints != paintsBefore {
					t.Fatalf("step %d: Paints mutated %d -> %d", step, paintsBefore, pipe.counters.Paints)
				}
				if pipe.render.hasPresented != hasPresentedBefore {
					t.Fatalf("step %d: hasPresented mutated", step)
				}
				if pipe.render.presentedScene() != frontSceneBefore {
					t.Fatalf("step %d: front Scene swapped before PONR", step)
				}
				if !pipe.render.visualStale {
					t.Fatalf("step %d: expected visualStale=true after unwind", step)
				}
				if tree.ids.rev != idRevBefore {
					t.Fatalf("step %d: ids.rev mutated %d -> %d", step, idRevBefore, tree.ids.rev)
				}
				if _, exists := tree.ids.semNodeByID["node-v1"]; exists {
					t.Fatalf("step %d: staged explicit ID node-v1 leaked into live t.ids", step)
				}
				if tree.sem.tree != semTreeBefore {
					t.Fatalf("step %d: live SemanticTree mutated before PONR", step)
				}
				if animReconcileBefore != 1 || len(tree.anim.reconcileIDs) != 0 {
					t.Fatalf("step %d: deactivated overlay anim reconcileID must clear on rollback (P1-4): rec=%d->%d",
						step, animReconcileBefore, len(tree.anim.reconcileIDs))
				}
				if len(tree.anim.transitionIDs) != animTransitionBefore {
					t.Fatalf("step %d: live t.anim.transitionIDs mutated before PONR: trans=%d->%d",
						step, animTransitionBefore, len(tree.anim.transitionIDs))
				}
				if tree.presented.appTheme != presentedThemeBefore {
					t.Fatalf("step %d: presented.appTheme mutated before PONR", step)
				}
				if !tree.presented.pendingSync {
					t.Fatalf("step %d: rollback must arm durable presented.pendingSync", step)
				}
				hostNode := resolveNodeByRef(hc, hostRef)
				if prev, ok := tree.presented.prevMap[hostNode.id]; !ok || !prev.hasStyle || !approxFloat32(prev.rs.bg.R, 0.2, 1e-3) {
					t.Fatalf("step %d: Plan-A prevMap must retain pre-frame presented snapshot across rollback, got ok=%v prev=%+v", step, ok, prev)
				}
				if zeroTF.ownerApp != zeroTFBefore.ownerApp || zeroTF.textDep.host != nil || zeroTF.selDep.host != nil || zeroTF.historyDep.host != nil {
					t.Fatalf("step %d: zero-value TextFieldState was mutated before PONR: %+v", step, zeroTF)
				}

				// Subsequent clean frame consumes prevMap, starts transition from old presented color, and converges with 0 Oracle drift.
				hc.Frame()
				assertVerifyClean(t, hc)
				if len(tree.presented.prevMap) != 0 {
					t.Fatalf("step %d: recovery visible frame must clear prevMap, got len=%d", step, len(tree.presented.prevMap))
				}
				if _, exists := tree.ids.semNodeByID["node-v1"]; !exists {
					t.Fatalf("step %d: node-v1 missing after clean recovery frame", step)
				}
			})
		}
	})

	t.Run("cross_app_TextFieldState_conflict_and_nil_root_rollback", func(t *testing.T) {
		t.Parallel()
		otherApp := NewApp()
		foreignTF := NewTextFieldState("foreign")
		foreignTF.ownerApp = otherApp

		useForeign := NewState(false)
		showRoot := NewState(true)
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if !showRoot.Get(cx) {
				return nil
			}
			var field Element
			if useForeign.Get(cx) {
				field = EditableText(EditableTextSpec{State: foreignTF}).Style(NewStyle().Width(60).Height(20).Build())
			}
			return Column(
				Div().ID("ok-root").Style(NewStyle().Width(40).Height(20).Build()),
				field,
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		paintsBefore := pipe.counters.Paints
		useForeign.Set(true)
		panicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			hc.Frame()
		}()
		if !panicked {
			t.Fatal("expected cross-App TextFieldState ownership panic before PONR")
		}
		if pipe.counters.Paints != paintsBefore {
			t.Fatalf("cross-App panic must not swap Paints: %d -> %d", paintsBefore, pipe.counters.Paints)
		}
		useForeign.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)

		// Empty root pre-PONR panic preserves live presented state.
		showRoot.Set(false)
		pipe.beforePublishStepHook = func(step int) {
			if step == 1 {
				panic("empty root pre-PONR panic")
			}
		}
		panicked = false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected empty root pre-PONR panic")
		}
		if !pipe.render.hasPresented {
			t.Fatal("empty root pre-PONR panic must not clear hasPresented")
		}
		hc.Frame()
		assertVerifyClean(t, hc)
	})

	t.Run("idIndexScratch_not_staged_guard_zero_live_writes_and_thin_wrappers", func(t *testing.T) {
		t.Parallel()
		refA := NewRef()
		refB := NewRef()
		hc := newAnimManualHeadless(t, Column(
			WithSemantics(
				NewSemantics().Role(RoleListBox).ActiveDescendant(refB).Build(),
				Div().ID("explicit-a").Ref(refA).Style(NewStyle().Width(60).Height(30).Build()),
			),
			WithSemantics(
				NewSemantics().Role(RoleOption).Label("option-b").Build(),
				Div(Text("option-b")).Ref(refB).Style(NewStyle().Width(40).Height(20).Build()),
			),
			ScrollView(ScrollViewSpec{
				Controller: NewScrollController(),
				Child:      Div().Style(NewStyle().Width(80).Height(120).Build()),
			}).Style(NewStyle().Width(80).Height(40).Build()),
			Overlay(OverlaySpec{
				Content: func(*Cx) Element {
					return Div().ID("ov-id").Style(NewStyle().Width(40).Height(20).Build())
				},
			}),
		), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		tree := pipe.tree

		// Clean frame: stageIDIndexRebuild -> !s.staged, commitIDIndexRebuild preserves all 7 maps + rev + dirty.
		tree.ids.dirty = false
		revBefore := tree.ids.rev
		lenPath := len(tree.ids.pathByID)
		lenIDByPath := len(tree.ids.idByPath)
		lenExplicit := len(tree.ids.explicitByBareID)
		lenDisambig := len(tree.ids.disambigByID)
		lenByDisambig := len(tree.ids.byDisambigID)
		lenSemID := len(tree.ids.semIDByNode)
		lenSemNode := len(tree.ids.semNodeByID)
		dupBefore := len(tree.ids.duplicateErrors)

		var sc idIndexScratch
		activeIDs := tree.stageIDIndexRebuild(&sc)
		if sc.staged || activeIDs != &tree.ids {
			t.Fatalf("clean idIndex must not stage: staged=%v activeIDs==live:%v", sc.staged, activeIDs == &tree.ids)
		}
		tree.commitIDIndexRebuild(&sc)
		sc.reset()
		if tree.ids.rev != revBefore || tree.ids.dirty ||
			len(tree.ids.pathByID) != lenPath ||
			len(tree.ids.idByPath) != lenIDByPath ||
			len(tree.ids.explicitByBareID) != lenExplicit ||
			len(tree.ids.disambigByID) != lenDisambig ||
			len(tree.ids.byDisambigID) != lenByDisambig ||
			len(tree.ids.semIDByNode) != lenSemID ||
			len(tree.ids.semNodeByID) != lenSemNode ||
			len(tree.ids.duplicateErrors) != dupBefore {
			t.Fatal("commitIDIndexRebuild with !s.staged mutated live idIndex")
		}

		// Direct stageIDIndexRebuild + stageSemanticsExportPhase without commit must perform ZERO live mutations.
		tree.ids.dirty = true
		tree.sem.dirty = true
		semCacheLenBefore := len(tree.sem.cache)
		liveSemTreeBefore := tree.sem.tree
		stagedIDs := tree.stageIDIndexRebuild(&sc)
		if !sc.staged || stagedIDs == &tree.ids {
			t.Fatal("dirty idIndex must stage into scratch")
		}
		var semSc semExportScratch
		pipe.stageSemanticsExportPhase(tree.rootNode(), 320, 200, true, tree.refs, stagedIDs, &sc, &semSc)
		if pipe.publishScratch.stagedSem.stage != semStageFull {
			t.Fatalf("expected semStageFull, got %v", pipe.publishScratch.stagedSem.stage)
		}
		pipe.publishScratch.stagedSem = stagedSemExport{}
		if tree.ids.rev != revBefore || !tree.ids.dirty {
			t.Fatal("staging ID index mutated live t.ids")
		}
		if tree.sem.tree != liveSemTreeBefore || !tree.sem.dirty || len(tree.sem.cache) != semCacheLenBefore {
			t.Fatal("staging semantics export mutated live t.sem")
		}
		sc.reset()
		semSc.reset()

		// Exercise thin wrappers: rebuildIDIndex, runSemanticsExportPhase, claimLiveLayers,
		// commitLiveHandles, and runPresentStagesWithRestart.
		tree.rebuildIDIndex()
		if tree.ids.rev != revBefore+1 || tree.ids.dirty {
			t.Fatalf("rebuildIDIndex failed: rev=%d dirty=%v", tree.ids.rev, tree.ids.dirty)
		}
		pipe.runSemanticsExportPhase(tree.rootNode(), 320, 200, true)
		if tree.sem.tree == nil {
			t.Fatal("runSemanticsExportPhase produced nil tree")
		}
		nodeA := tree.sem.tree.byID["explicit-a"]
		if nodeA == nil || nodeA.activeDescendantID == "" {
			t.Fatalf("ActiveDescendant lost on direct runSemanticsExportPhase: %+v", nodeA)
		}

		if err := pipe.claimLiveLayers(); err != nil {
			t.Fatalf("claimLiveLayers: %v", err)
		}
		if got := len(pipe.handleIndex.sealed.scroll); got != 1 {
			t.Fatalf("claimed ScrollControllers = %d, want 1", got)
		}
		if err := pipe.commitLiveHandles(); err != nil {
			t.Fatalf("commitLiveHandles: %v", err)
		}
		st := presentRestartState{
			width:     320,
			height:    200,
			scale:     1,
			baseTheme: LightTheme(),
			baseDir:   LayoutDirectionLeftToRight,
		}
		pipe.runPresentStagesWithRestart(&st)
	})
}

// #5: TestStyleOverflowRowCollapsedTransitionTargetRestore verifies two-pass collapsed target
// restore for single/nested OverflowRow, removing sTextColor to inherit, nested WithTheme,
// Text/EditableText/Canvas/Overlay children, and clearing Canvas anim when paintFn is removed.
func TestStyleOverflowRowCollapsedTransitionTargetRestore(t *testing.T) {
	t.Parallel()

	rowWidth := NewState[float32](300)
	targetRed := NewState(false)
	clearOwnTextColor := NewState(false)
	enableCanvasPaint := NewState(true)
	itemRef := NewRef()
	txtRef := NewRef()
	cvsRef := NewRef()
	ovTextRef := NewRef()
	tfState := NewTextFieldState("abc")

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		bg := testRGB(0.1, 0.2, 0.9)
		if targetRed.Get(cx) {
			bg = testRGB(0.9, 0.1, 0.1)
		}
		sb := NewStyle().Width(100).Height(30).
			Background(bg).
			Transition(200 * time.Millisecond).Ease(Linear)
		if !clearOwnTextColor.Get(cx) {
			sb.TextColor(testRGB(0.2, 0.2, 0.8))
		}
		var paintFn func(*Painter)
		if enableCanvasPaint.Get(cx) {
			paintFn = func(p *Painter) {
				p.FillRect(0, 0, 10, 10, testRGB(0.4, 0.4, 0.4))
			}
		}
		return Div(
			OverflowRow(OverflowRowSpec{
				Items: []OverflowItemSpec{
					{
						Priority: 10,
						Child:    Div().Style(NewStyle().Width(120).Height(30).Build()),
					},
					{
						Priority: 1,
						Child: Div(
							WithTheme(DarkTheme(), Column(
								Text("hello").Ref(txtRef),
								EditableText(EditableTextSpec{State: tfState}).Style(NewStyle().Width(40).Height(16).Build()),
								Canvas(paintFn).Ref(cvsRef).Style(NewStyle().Width(12).Height(12).Build()),
								Overlay(OverlaySpec{
									Content: func(*Cx) Element {
										return Text("ov").Ref(ovTextRef)
									},
								}),
							)),
						).Ref(itemRef).Style(sb.Build()),
					},
				},
			}).Style(NewStyle().Width(rowWidth.Get(cx)).Height(40).Build()),
		).Style(NewStyle().TextColor(testRGB(0.1, 0.8, 0.2)).Build())
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	// Start transition and advance halfway (100ms of 200ms).
	targetRed.Set(true)
	clearOwnTextColor.Set(true)
	hc.Frame()
	hc.Advance(100 * time.Millisecond)
	assertVerifyClean(t, hc)

	item := resolveNodeByRef(hc, itemRef)
	if !approxFloat32(item.cold.dynStyle.resolved.bg.R, 0.5, 0.06) {
		t.Fatalf("mid-transition item bg.R = %v, want ~0.5", item.cold.dynStyle.resolved.bg.R)
	}

	// Collapse item mid-transition by shrinking OverflowRow width + remove Canvas paintFn.
	rowWidth.Set(140)
	enableCanvasPaint.Set(false)
	hc.Frame()
	assertVerifyClean(t, hc)

	if item.flags&flagCollapsed == 0 {
		t.Fatal("expected item to be collapsed after shrinking OverflowRow")
	}
	if !approxColor(item.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
		t.Fatalf("collapsed item bg = %+v, want restored target Red", item.cold.dynStyle.resolved.bg)
	}
	if item.cold.anim != nil {
		t.Fatal("collapsed item must have cold.anim cleared")
	}
	txt := resolveNodeByRef(hc, txtRef)
	if !approxColor(txt.cold.text.color, testRGB(0.1, 0.8, 0.2).Resolve(DarkTheme())) {
		t.Fatalf("collapsed descendant text color = %+v, want inherited Green", txt.cold.text.color)
	}

	// Expand again on a later frame: must show clean logical target (Red), never solidified mid-flight color.
	rowWidth.Set(300)
	hc.Frame()
	assertVerifyClean(t, hc)
	if item.flags&flagCollapsed != 0 {
		t.Fatal("item should be unfolded after expanding OverflowRow")
	}
	if !approxColor(item.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
		t.Fatalf("re-expanded item bg = %+v, want logical target Red", item.cold.dynStyle.resolved.bg)
	}

	t.Run("pure_layout_resize_collapse_with_cached_style_oracle_clean", func(t *testing.T) {
		t.Parallel()
		// Cache immutable Style values outside Func so collapsing via window Resize skips Phase 2 completely.
		parentStyle := NewStyle().WidthPercent(100).TextColor(testRGB(0.1, 0.8, 0.2)).Build()
		anchorStyle := NewStyle().Width(140).Height(30).Build()
		styleA := NewStyle().Width(100).Height(30).
			Background(testRGB(0.1, 0.2, 0.9)).
			ScaleEffect(1.0).
			Transition(200 * time.Millisecond).Ease(Linear).Build()
		styleB := NewStyle().Width(100).Height(30).
			Background(testRGB(0.9, 0.1, 0.1)).
			ScaleEffect(2.0).
			Transition(200 * time.Millisecond).Ease(Linear).Build()
		rowStyle := NewStyle().WidthPercent(100).Height(40).Build()

		useB := NewState(false)
		useAltParentText := NewState(false)
		itemRef := NewRef()
		inhChildRef := NewRef()
		inhTextRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			pStyle := parentStyle
			if useAltParentText.Get(cx) {
				pStyle = NewStyle().WidthPercent(100).TextColor(testRGB(0.8, 0.2, 0.7)).Build()
			}
			itStyle := styleA
			if useB.Get(cx) {
				itStyle = styleB
			}
			return Div(
				OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{Priority: 10, Child: Div().Style(anchorStyle)},
						{
							Priority: 1,
							Child: Div(
								Div(Text("inherited").Ref(inhTextRef)).Ref(inhChildRef).Style(
									NewStyle().Transition(200 * time.Millisecond).Ease(Linear).Build(),
								),
							).Ref(itemRef).Style(itStyle),
						},
					},
				}).Style(rowStyle),
			).Style(pStyle)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Trigger explicit bg+scale transition on item AND inherited text transition on inhChild.
		useB.Set(true)
		useAltParentText.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		item := resolveNodeByRef(hc, itemRef)
		inhChild := resolveNodeByRef(hc, inhChildRef)
		if !approxFloat32(item.cold.dynStyle.resolved.bg.R, 0.5, 0.06) || !item.cold.dynStyle.hasEffOverride {
			t.Fatalf("mid-transition item state unexpected: bg=%+v eff=%v/%v",
				item.cold.dynStyle.resolved.bg, item.cold.dynStyle.hasEffOverride, item.cold.dynStyle.effScale)
		}
		if inhChild.cold.anim == nil || !inhChild.cold.anim.hasTarget || inhChild.cold.anim.targetHasRawText {
			t.Fatalf("inherited child nodeAnimCold target metadata invalid: %+v", inhChild.cold.anim)
		}

		// Pure layout Resize at the SAME timestamp collapses item without re-running Phase 2 on item/inhChild.
		hc.Resize(160, 200, 1)
		hc.Frame()
		assertVerifyClean(t, hc)
		if item.flags&flagCollapsed == 0 || item.cold.anim != nil || inhChild.cold.anim != nil {
			t.Fatalf("pure-layout collapse must clear cold.anim: collapsed=%v itemAnim=%v childAnim=%v",
				item.flags&flagCollapsed != 0, item.cold.anim != nil, inhChild.cold.anim != nil)
		}
		if !approxColor(item.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
			t.Fatalf("pure-layout collapsed item bg = %+v, want logical target Red", item.cold.dynStyle.resolved.bg)
		}
		if item.cold.dynStyle.hasEffOverride {
			t.Fatal("pure-layout collapsed item must clear hasEffOverride")
		}
		// Inherited child MUST keep sTextColor unset (no literal pollution!).
		if inhChild.cold.dynStyle.resolved.set[0]&sTextColor != 0 || inhChild.cold.dynStyle.hasRawTextColor {
			t.Fatalf("pure-layout collapsed inherited child polluted with literal sTextColor: set=%x hasRaw=%v",
				inhChild.cold.dynStyle.resolved.set[0]&sTextColor, inhChild.cold.dynStyle.hasRawTextColor)
		}
		inhText := resolveNodeByRef(hc, inhTextRef)
		if !approxColor(inhText.cold.text.color, testRGB(0.8, 0.2, 0.7).Resolve(LightTheme())) {
			t.Fatalf("pure-layout collapsed descendant text = %+v, want logical target purple", inhText.cold.text.color)
		}

		// Resize wider to unfold: must show clean logical targets and pass Oracle with zero drift.
		hc.Resize(320, 200, 1)
		hc.Frame()
		assertVerifyClean(t, hc)
		if item.flags&flagCollapsed != 0 {
			t.Fatal("expected item unfolded after resizing wider")
		}
		if !approxColor(item.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
			t.Fatalf("unfolded item bg = %+v, want Red", item.cold.dynStyle.resolved.bg)
		}
		es, _, _ := nodeVisualEffect(item)
		if !approxFloat32(es, 2.0, 1e-3) {
			t.Fatalf("unfolded item scale = %v, want 2.0", es)
		}
	})
}

// #6: TestStyleSingleSegmentTransitionZeroLayoutAndPrevTextSSOT verifies single-segment target change
// triggers 0 Layouts, static->dynamic first transition starts from presented value, nested component/
// ErrorBoundary fallback inherit old color, and Elevation/DefaultBackground clear colorTokens.
func TestStyleSingleSegmentTransitionZeroLayoutAndPrevTextSSOT(t *testing.T) {
	t.Parallel()

	t.Run("single_segment_target_change_zero_layouts_and_static_to_dynamic_entry", func(t *testing.T) {
		t.Parallel()
		step := NewState(0)
		boxRef := NewRef()
		elevRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			st := step.Get(cx)
			var boxStyle Style
			switch st {
			case 0:
				boxStyle = NewStyle().Width(60).Height(30).Background(testRGB(0.1, 0.1, 0.9)).Build()
			case 1:
				boxStyle = NewStyle().Width(60).Height(30).Background(testRGB(0.9, 0.1, 0.1)).
					Transition(200 * time.Millisecond).Ease(Linear).Build()
			default:
				boxStyle = NewStyle().Width(60).Height(30).Background(testRGB(0.1, 0.9, 0.1)).
					Transition(200 * time.Millisecond).Ease(Linear).Build()
			}
			elevStyle := NewStyle().Width(40).Height(20).Elevation(ElevationRaised).
				Transition(200 * time.Millisecond).Ease(Linear).Build()
			if st >= 1 {
				elevStyle = NewStyle().Width(40).Height(20).DefaultBackground(testRGB(0.8, 0.4, 0.1)).
					Transition(200 * time.Millisecond).Ease(Linear).Build()
			}
			return Column(
				Div().Ref(boxRef).Style(boxStyle),
				Div().Ref(elevRef).Style(elevStyle),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		if box.cold != nil && box.cold.dynStyle != nil {
			t.Fatal("pure static node must not allocate dynStyle before transition")
		}

		// Transition 0 -> 1: static -> dynamic starts from Blue (0.1, 0.1, 0.9).
		step.Set(1)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		if !approxFloat32(box.cold.dynStyle.resolved.bg.R, 0.5, 0.06) || !approxFloat32(box.cold.dynStyle.resolved.bg.B, 0.5, 0.06) {
			t.Fatalf("static->dynamic halfway bg = %+v, want ~(0.5, 0.1, 0.5)", box.cold.dynStyle.resolved.bg)
		}
		elev := resolveNodeByRef(hc, elevRef)
		if elev.cold.dynStyle.resolved.colorTokens.get(colorTokenSlotBg) != colorTokenLiteral {
			t.Fatalf("active bg transition over Elevation/DefaultBackground must clear bg colorToken to literal")
		}

		hc.Advance(120 * time.Millisecond)
		assertVerifyClean(t, hc)

		// Transition 1 -> 2: single-segment target change must incur 0 Layouts.
		layoutsBefore := hc.Counters().Layouts
		step.Set(2)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("single-segment color transition must incur 0 Layouts: %d -> %d", layoutsBefore, hc.Counters().Layouts)
		}
		if !approxFloat32(box.cold.dynStyle.resolved.bg.G, 0.5, 0.06) {
			t.Fatalf("step 1->2 halfway bg.G = %v, want ~0.5", box.cold.dynStyle.resolved.bg.G)
		}
	})

	t.Run("nested_component_and_error_boundary_fallback_inherit_old_text_color", func(t *testing.T) {
		t.Parallel()
		parentCol := NewState(testRGB(0.1, 0.1, 0.9))
		failChild := NewState(false)
		addTrans := NewState(false)
		fbRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Func(func(cx2 *Cx) Element {
					return ErrorBoundary(
						func(cx3 *Cx) Element {
							if failChild.Get(cx3) {
								panic(errors.New("boom"))
							}
							return Div().Style(NewStyle().Width(40).Height(20).Build())
						},
						func(_ error, _ func()) Element {
							sb := NewStyle().Width(40).Height(20)
							if addTrans.Get(cx2) {
								sb.TextColor(testRGB(0.9, 0.1, 0.1)).Transition(200 * time.Millisecond).Ease(Linear)
							}
							return Div(Text("fb")).Ref(fbRef).Style(sb.Build())
						},
					)
				}),
			).Style(NewStyle().TextColor(parentCol.Get(cx)).Build())
		}), true)
		hc.Settle()
		failChild.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)

		parentCol.Set(testRGB(0.1, 0.9, 0.1))
		addTrans.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		fb := resolveNodeByRef(hc, fbRef)
		if !approxFloat32(fb.cold.dynStyle.resolved.textColor.R, 0.5, 0.06) ||
			!approxFloat32(fb.cold.dynStyle.resolved.textColor.B, 0.5, 0.06) {
			t.Fatalf("fallback child text transition = %+v, want ~(0.5, 0.1, 0.5)", fb.cold.dynStyle.resolved.textColor)
		}
	})
}

// #7: TestOverlayFirstTextTransitionStartsFromPresentedHostColor verifies
// overlayCold.{hasPresentedInheritedTextColor, presentedInheritedTextColor},
// literal transparent-black Color{} not falling back to ColorText, and panic retry.
func TestOverlayFirstTextTransitionStartsFromPresentedHostColor(t *testing.T) {
	t.Parallel()

	t.Run("overlay_inherits_presented_host_red_and_survives_pre_PONR_panic_retry", func(t *testing.T) {
		t.Parallel()
		hostColor := NewState(testRGB(0.9, 0.1, 0.1))
		addChildTrans := NewState(false)
		childRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Content: func(ocx *Cx) Element {
						sb := NewStyle().Width(60).Height(30)
						if addChildTrans.Get(ocx) {
							sb.Transition(200 * time.Millisecond).Ease(Linear)
						}
						return Div(Text("ov")).Ref(childRef).Style(sb.Build())
					},
				}),
			).Style(NewStyle().TextColor(hostColor.Get(cx)).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		hostColor.Set(testRGB(0.1, 0.9, 0.1))
		addChildTrans.Set(true)
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("overlay text retry panic")
			}
		}
		func() {
			defer func() { _ = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil

		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		child := resolveNodeByRef(hc, childRef)
		got := child.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.G, 0.5, 0.06) {
			t.Fatalf("overlay child halfway text color = %+v, want ~(0.5, 0.5, 0.1)", got)
		}
	})

	t.Run("literal_transparent_black_does_not_fallback_to_ColorText", func(t *testing.T) {
		t.Parallel()
		hostColor := NewState(Color{}) // literal RGBA(0,0,0,0)
		addChildTrans := NewState(false)
		childRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Overlay(OverlaySpec{
					Content: func(ocx *Cx) Element {
						sb := NewStyle().Width(60).Height(30)
						if addChildTrans.Get(ocx) {
							sb.Transition(200 * time.Millisecond).Ease(Linear)
						}
						return Div(Text("ov")).Ref(childRef).Style(sb.Build())
					},
				}),
			).Style(NewStyle().TextColor(hostColor.Get(cx)).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hostColor.Set(testRGBA(1, 1, 1, 1))
		addChildTrans.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		child := resolveNodeByRef(hc, childRef)
		got := child.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.A, 0.5, 0.06) || !approxFloat32(got.R, 0.5, 0.06) {
			t.Fatalf("transparent black host text color fell back: got %+v, want A~0.5 R~0.5", got)
		}
	})
}

// #8: TestStyleTransitionGlobalKeyMigrationUsesOldInheritedText verifies GlobalKey migration
// captures old ancestor inherited text/theme before re-parenting, including old parent changing
// color then unmounting, cross-WithTheme, and migration under skipPaint.
func TestStyleTransitionGlobalKeyMigrationUsesOldInheritedText(t *testing.T) {
	t.Parallel()

	t.Run("globalKey_migration_across_parents_and_themes", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		migrated := NewState(false)
		oldParentColor := NewState(testRGB(0.9, 0.1, 0.1))
		targetRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			movingChild := Div(Text("moved")).GlobalKey(gk).Ref(targetRef).Style(
				NewStyle().Width(50).Height(20).Transition(200 * time.Millisecond).Ease(Linear).Build(),
			)
			if !migrated.Get(cx) {
				return Column(
					Div(movingChild).Style(NewStyle().TextColor(oldParentColor.Get(cx)).Build()),
					WithTheme(DarkTheme(), Div().Style(NewStyle().TextColor(testRGB(0.1, 0.1, 0.9)).Build())),
				)
			}
			return Column(
				WithTheme(DarkTheme(), Div(movingChild).Style(NewStyle().TextColor(testRGB(0.1, 0.1, 0.9)).Build())),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		oldParentColor.Set(testRGB(0.1, 0.9, 0.1))
		migrated.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		node := resolveNodeByRef(hc, targetRef)
		got := node.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("migrated GlobalKey halfway text color = %+v, want ~(0.5, 0.1, 0.5) from old Red", got)
		}
	})

	t.Run("globalKey_migration_under_skipPaint_preserves_old_inherited_color", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		migrated := NewState(false)
		targetRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			moving := Div(Text("m")).GlobalKey(gk).Ref(targetRef).Style(
				NewStyle().Width(40).Height(20).Transition(200 * time.Millisecond).Ease(Linear).Build(),
			)
			if !migrated.Get(cx) {
				return Div(moving).Style(NewStyle().TextColor(testRGB(0.9, 0.1, 0.1)).Build())
			}
			return Div(moving).Style(NewStyle().TextColor(testRGB(0.1, 0.9, 0.1)).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		migrated.Set(true)
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		node := resolveNodeByRef(hc, targetRef)
		got := node.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.G, 0.5, 0.06) {
			t.Fatalf("skipPaint migrated GlobalKey halfway color = %+v, want ~(0.5, 0.5, 0.1)", got)
		}
	})
}

// #9: TestStyle25DTransitionDirtyAndDynamicScaleCooldown verifies staggered ScaleEffect/RotationEffect,
// 6-channel x 3-mode ADR-033 matrix, 160ms scale cooldown expiration bypassing paintSub short-circuit,
// and retirement to static style clearing cold.anim via styleTx.
func TestStyle25DTransitionDirtyAndDynamicScaleCooldown(t *testing.T) {
	t.Parallel()

	t.Run("staggered_scale_rotation_cooldown_short_circuit_and_retire_to_static", func(t *testing.T) {
		t.Parallel()
		scaleVal := NewState[float32](1)
		rotVal := NewState[float32](0)
		isStatic := NewState(false)
		pbDummy := NewState(testRGB(0.3, 0.3, 0.3))
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			if isStatic.Get(cx) {
				return Div().Ref(boxRef).Style(
					NewStyle().Width(50).Height(50).ScaleEffect(scaleVal.Get(cx)).RotationEffect(rotVal.Get(cx)).Build(),
				)
			}
			return Div().Ref(boxRef).Style(
				NewStyle().Width(50).Height(50).
					ScaleEffect(scaleVal.Get(cx)).
					RotationEffect(rotVal.Get(cx)).
					Transition(200 * time.Millisecond).Ease(Linear).
					Build(),
			).Paint(PaintBindings{
				Background: pbDummy,
			})
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		pipe := hc.pipeline()

		scaleVal.Set(2)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		// At t=100ms, start rotation transition; scale finishes at t=200ms (+2ns float32 rounding).
		rotVal.Set(1.0)
		hc.Frame()
		hc.Advance(101 * time.Millisecond)
		assertVerifyClean(t, hc)

		gotS, gotR, _ := nodeVisualEffect(box)
		if !approxFloat32(gotS, 2.0, 0.05) || !approxFloat32(gotR, 0.5, 0.06) {
			t.Fatalf("at t=201ms: scale=%v rot=%v, want ~2.0 and ~0.5", gotS, gotR)
		}
		if pipe.paintWantScaleLayer(box) {
			t.Fatal("expected scale layer mode to clear immediately once scale settles (no 160ms cooldown)")
		}

		// Advance past rotation settle: cold.anim must be cleared once all channels settle.
		hc.Advance(200 * time.Millisecond)
		assertVerifyClean(t, hc)
		if box.cold.anim != nil {
			t.Fatal("expected cold.anim to be cleared once all channels settle")
		}

		// Retire to pure static mid-transition: styleTx must clear cold.anim.
		scaleVal.Set(1.5)
		hc.Frame()
		hc.Advance(50 * time.Millisecond)
		if box.cold.anim == nil {
			t.Fatal("expected active anim mid-transition before retiring to static")
		}
		isStatic.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		if box.cold != nil && box.cold.anim != nil {
			t.Fatal("retiring to static style must clear cold.anim via styleTx")
		}
	})

	t.Run("six_channels_x_3_motion_modes_and_animated_color_settle", func(t *testing.T) {
		t.Parallel()
		toggled := NewState(false)
		boxRef := NewRef()
		var colorAnim Animated[Color]
		colorAnim.Set(testRGB(0.1, 0.2, 0.9))
		settledCount := 0

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			bg := testRGB(0.1, 0.1, 0.9)
			border := testRGB(0.1, 0.9, 0.1)
			txt := testRGB(0.9, 0.9, 0.1)
			op := float32(1)
			sc := float32(1)
			rot := float32(0)
			if toggled.Get(cx) {
				bg = testRGB(0.9, 0.1, 0.1)
				border = testRGB(0.9, 0.1, 0.9)
				txt = testRGB(0.1, 0.9, 0.9)
				op = 0.2
				sc = 2
				rot = 1
				colorAnim.AnimateTo(cx, testRGB(0.9, 0.2, 0.2), Timing{}.Duration(200*time.Millisecond)).OnSettled(func(*Cx) {
					settledCount++
				})
			}
			_ = colorAnim.Value(cx)
			return Div(Text("6ch")).Ref(boxRef).Style(
				NewStyle().Width(60).Height(30).
					Background(bg).
					BorderWidth(1).BorderColor(border).
					TextColor(txt).
					Opacity(op).
					ScaleEffect(sc).
					RotationEffect(rot).
					Transition(200 * time.Millisecond).Ease(Linear).
					Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		app := hc.App().(*App)
		box := resolveNodeByRef(hc, boxRef)

		toggled.Set(true)
		hc.Frame()
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)

		// Full -> MotionWithoutMovement: movement snaps, colors/opacity & Animated[Color] keep interpolating.
		app.setMotionMode(platform.MotionWithoutMovement)
		hc.Frame()
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)

		gotS, gotR, _ := nodeVisualEffect(box)
		if !approxFloat32(gotS, 2, 1e-4) || !approxFloat32(gotR, 1, 1e-4) {
			t.Fatalf("WithoutMovement must snap movement channels: scale=%v rot=%v", gotS, gotR)
		}
		if !approxFloat32(box.opacity, 0.6, 0.06) {
			t.Fatalf("WithoutMovement must keep opacity interpolating: got %v want ~0.6", box.opacity)
		}
		if !approxFloat32(box.cold.dynStyle.resolved.bg.R, 0.5, 0.06) {
			t.Fatalf("WithoutMovement must keep bg interpolating: got %v want ~0.5", box.cold.dynStyle.resolved.bg.R)
		}
		if settledCount != 0 {
			t.Fatalf("WithoutMovement must not advance Animated[Color] settle: count=%d", settledCount)
		}

		// WithoutMovement -> MotionInstant: all channels snap, Animated[Color] settles asynchronously once.
		app.setMotionMode(platform.MotionInstant)
		hc.Settle()
		assertVerifyClean(t, hc)
		if !approxFloat32(box.opacity, 0.2, 1e-4) ||
			!approxColor(box.cold.dynStyle.resolved.bg, testRGB(0.9, 0.1, 0.1).Resolve(LightTheme())) {
			t.Fatalf("MotionInstant must snap opacity and bg immediately")
		}
		if settledCount != 1 {
			t.Fatalf("MotionInstant must fire Animated[Color] OnSettled exactly once, got %d", settledCount)
		}
	})
}

// #10: TestStyleHoverNoStatesCursorAndClassifyStyleDiff verifies styleSpecIsStaticOnly,
// hover without state table (0 state flags, 0 cursor misdetection), PointerDown/PointerUp
// syncInteractionFlags, isNodeOpaque reacting to dyn.hasEffOverride, and 4-level classifyStyleDiff.
func TestStyleHoverNoStatesCursorAndClassifyStyleDiff(t *testing.T) {
	t.Parallel()

	t.Run("styleSpecIsStaticOnly_matrix_and_zero_dynStyle_alloc", func(t *testing.T) {
		t.Parallel()
		sStatic25D := NewStyle().Width(40).Height(20).ScaleEffect(1.5).RotationEffect(0.2).Build()
		sEnterExit := NewStyle().Width(40).Height(20).EnterTiming(Timing{}.Duration(100 * time.Millisecond)).Build()
		sZeroTrans := NewStyle().Width(40).Height(20).Transition(0).Build()
		sPosTrans := NewStyle().Width(40).Height(20).Transition(100 * time.Millisecond).Build()
		sHover := NewStyle().Width(40).Height(20).Hover(NewStyle().Opacity(0.5).Build()).Build()

		if !styleSpecIsStaticOnly(sStatic25D.spec) {
			t.Fatal("static 2.5D style must be static-only")
		}
		if !styleSpecIsStaticOnly(sEnterExit.spec) {
			t.Fatal("Enter/Exit-only style must be static-only")
		}
		if !styleSpecIsStaticOnly(sZeroTrans.spec) {
			t.Fatal("Transition(0) style must be static-only")
		}
		if styleSpecIsStaticOnly(sPosTrans.spec) {
			t.Fatal("positive Transition style must NOT be static-only")
		}
		if styleSpecIsStaticOnly(sHover.spec) {
			t.Fatal("style with states must NOT be static-only")
		}

		staticRef := NewRef()
		hc := newAnimManualHeadless(t, Div().Ref(staticRef).Style(sStatic25D), true)
		hc.Settle()
		assertVerifyClean(t, hc)
		n := resolveNodeByRef(hc, staticRef)
		if n.cold != nil && n.cold.dynStyle != nil {
			t.Fatal("static 2.5D node must not allocate dynStyle")
		}
	})

	t.Run("hover_without_states_cursor_pointer_active_and_isNodeOpaque_effOverride", func(t *testing.T) {
		t.Parallel()
		noStatesRef := NewRef()
		withActiveRef := NewRef()
		transRef := NewRef()
		scaleToggle := NewState(false)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sc := float32(1)
			if scaleToggle.Get(cx) {
				sc = 1.5
			}
			return Column(
				Div().Ref(noStatesRef).Style(
					NewStyle().Width(80).Height(30).Cursor(CursorPointer).Build(),
				),
				Div().Ref(withActiveRef).Style(
					NewStyle().Width(80).Height(30).
						Background(testRGB(0.2, 0.2, 0.8)).
						Active(NewStyle().Background(testRGB(0.8, 0.2, 0.2)).Build()).
						Build(),
				),
				Div().Ref(transRef).Style(
					NewStyle().Width(80).Height(30).
						Background(testRGB(0.2, 0.6, 0.2)).
						ScaleEffect(sc).
						Transition(200*time.Millisecond).Ease(Linear).
						Build(),
				),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		noStates := resolveNodeByRef(hc, noStatesRef)
		withActive := resolveNodeByRef(hc, withActiveRef)
		transNode := resolveNodeByRef(hc, transRef)

		hc.SetWindowActive(true)
		// Hover over no-states node: cursor resolves to CursorPointer, 0 extra Paints.
		paintsBefore := hc.Counters().Paints
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PositionX: noStates.bounds.X + 10,
			PositionY: noStates.bounds.Y + 10,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore {
			t.Fatalf("hovering node with no state table must not repaint: %d -> %d", paintsBefore, hc.Counters().Paints)
		}
		if noStates.dirty&dirtyStyle != 0 {
			t.Fatal("hovering node with no state table must not mark dirtyStyle")
		}
		if noStates.cold != nil && noStates.cold.dynStyle != nil {
			t.Fatal("hovering static node with no state table must not allocate dynStyle")
		}
		if got, ok := resolveWindowCursor(hc.win); !ok || got != CursorPointer {
			t.Fatalf("cursor over no-states node = (%v, %v), want (CursorPointer, true)", got, ok)
		}
		// Hover dynamic node with Transition but no state table: lastStateFlags stays 0 and 0 repaints.
		paintsBeforeTransHover := hc.Counters().Paints
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			PositionX: transNode.bounds.X + 10,
			PositionY: transNode.bounds.Y + 10,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBeforeTransHover {
			t.Fatalf("hovering transition-only node with no state table must not repaint")
		}
		if transNode.cold.dynStyle.lastStateFlags != 0 {
			t.Fatalf("transition-only node lastStateFlags = %#x, want 0", transNode.cold.dynStyle.lastStateFlags)
		}

		// PointerDown / PointerUp on node with Active state exercises syncInteractionFlags.
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Button:    corebridge.PointerButtonPrimary,
			PositionX: withActive.bounds.X + 10,
			PositionY: withActive.bounds.Y + 10,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if withActive.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive set on PointerDown")
		}
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Button:    corebridge.PointerButtonPrimary,
			PositionX: withActive.bounds.X + 10,
			PositionY: withActive.bounds.Y + 10,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if withActive.flags&flagHasActive != 0 {
			t.Fatal("expected flagHasActive cleared on PointerUp")
		}

		// isNodeOpaque reacts to dyn.hasEffOverride: opaque at scale=1, non-opaque during scale transition.
		if transNode.flags&flagOpaque == 0 {
			t.Fatal("expected opaque node at scale=1")
		}
		layoutsBefore := hc.Counters().Layouts
		scaleToggle.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("2.5D scale transition must incur 0 Layouts: %d -> %d", layoutsBefore, hc.Counters().Layouts)
		}
		if transNode.flags&flagOpaque != 0 {
			t.Fatal("node with active effScale != 1 must have flagOpaque == 0")
		}
	})

	t.Run("classifyStyleDiff_four_levels", func(t *testing.T) {
		t.Parallel()
		th := LightTheme()
		base := NewStyle().Width(40).Height(20).Background(testRGB(0.2, 0.2, 0.8)).Build().spec.core
		same := base
		paintOnly := NewStyle().Width(40).Height(20).Background(testRGB(0.8, 0.2, 0.2)).Build().spec.core
		timingOnly := NewStyle().Width(40).Height(20).Background(testRGB(0.2, 0.2, 0.8)).Transition(100 * time.Millisecond).Build().spec.core
		summaryOnly := NewStyle().Width(40).Height(20).Background(testRGB(0.2, 0.2, 0.8)).ScaleEffect(1.2).Build().spec.core
		layoutDiff := NewStyle().Width(80).Height(20).Background(testRGB(0.2, 0.2, 0.8)).Build().spec.core

		if got := classifyStyleDiff(&base, &same, th); got != styleDiffNone {
			t.Fatalf("same style diff = %v, want styleDiffNone", got)
		}
		if got := classifyStyleDiff(&base, &paintOnly, th); got != styleDiffPaintOnly {
			t.Fatalf("bg diff = %v, want styleDiffPaintOnly", got)
		}
		if got := classifyStyleDiff(&base, &timingOnly, th); got != styleDiffPaintOnly {
			t.Fatalf("timing diff = %v, want styleDiffPaintOnly", got)
		}
		if got := classifyStyleDiff(&base, &summaryOnly, th); got != styleDiffSummary {
			t.Fatalf("2.5D diff = %v, want styleDiffSummary", got)
		}
		if got := classifyStyleDiff(&base, &layoutDiff, th); got != styleDiffLayout {
			t.Fatalf("width diff = %v, want styleDiffLayout", got)
		}
	})
}

func TestRollbackStyleAnimTxRestoresPaintBindingsAndThemeShells(t *testing.T) {
	t.Parallel()

	t.Run("paint_bindings_bg_opacity_and_transition_raw_panic_steps_1_to_4", func(t *testing.T) {
		t.Parallel()
		for _, failStep := range []int{1, 2, 3, 4} {
			step := failStep
			t.Run("step_"+string(rune('0'+step)), func(t *testing.T) {
				t.Parallel()
				bgSig := NewState(testRGB(0.1, 0.2, 0.8))
				opSig := NewState[float32](1.0)
				transOpSig := NewState[float32](1.0)
				attachFresh := NewState(false)
				bgRef := NewRef()
				opRef := NewRef()
				transRef := NewRef()
				freshRef := NewRef()

				hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
					freshBox := Div().Ref(freshRef).Style(NewStyle().Width(40).Height(20).Background(testRGB(0.4, 0.4, 0.4)).Build())
					if attachFresh.Get(cx) {
						freshBox = freshBox.Paint(PaintBindings{Opacity: opSig})
					}
					return Column(
						Div().Ref(bgRef).Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
							Background: bgSig,
						}),
						Div().Ref(opRef).Style(NewStyle().Width(40).Height(20).Background(testRGB(0.2, 0.6, 0.3)).Build()).Paint(PaintBindings{
							Opacity: opSig,
						}),
						Div().Ref(transRef).Style(
							NewStyle().Width(40).Height(20).Background(testRGB(0.6, 0.3, 0.2)).
								Transition(200*time.Millisecond).Ease(Linear).Build(),
						).Paint(PaintBindings{
							Opacity: transOpSig,
						}),
						freshBox,
					)
				}), true)
				hc.Settle()
				assertVerifyClean(t, hc)

				bgNode := resolveNodeByRef(hc, bgRef)
				opNode := resolveNodeByRef(hc, opRef)
				transNode := resolveNodeByRef(hc, transRef)
				if opNode.opacity != 1 || opNode.flags&flagOpaque == 0 {
					t.Fatalf("step %d: initial opNode hot state = (opacity=%v opaque=%v), want (1, true)",
						step, opNode.opacity, opNode.flags&flagOpaque != 0)
				}

				// Mutate PaintBindings sources only (no Phase 1 prevMap entry) and trigger pre-PONR raw panic.
				bgSig.Set(testRGB(0.9, 0.2, 0.1))
				opSig.Set(0.4)
				transOpSig.Set(0.2)
				attachFresh.Set(true)
				pipe := hc.pipeline()
				pipe.beforePublishStepHook = func(s int) {
					if s == step {
						panic("pre-PONR paintBindings rollback panic")
					}
				}
				panicked := false
				func() {
					defer func() {
						if recover() != nil {
							panicked = true
						}
					}()
					hc.Frame()
				}()
				pipe.beforePublishStepHook = nil
				if !panicked {
					t.Fatalf("step %d: expected pre-PONR panic", step)
				}

				// Assert rollback restored hot n.opacity & flagOpaque, dirtied paintSub, and armed pendingSync.
				if opNode.opacity != 1 || opNode.flags&flagOpaque == 0 {
					t.Fatalf("step %d: hot/cold split after rollback: opacity=%v opaque=%v",
						step, opNode.opacity, opNode.flags&flagOpaque != 0)
				}
				if bgNode.cold.dynStyle.paintSub.state != computedDirty {
					t.Fatalf("step %d: bgNode paintSub state = %v, want computedDirty", step, bgNode.cold.dynStyle.paintSub.state)
				}
				freshNode := resolveNodeByRef(hc, freshRef)
				if freshNode.cold != nil && freshNode.cold.dynStyle != nil {
					t.Fatalf("step %d: newly created dynStyle on fresh PaintBindings node must roll back to nil", step)
				}
				if freshNode.opacity != 1 || freshNode.flags&flagOpaque == 0 {
					t.Fatalf("step %d: freshNode hot fields not restored after !hadDyn rollback: op=%v opaque=%v", step, freshNode.opacity, freshNode.flags&flagOpaque != 0)
				}
				if !pipe.tree.presented.pendingSync {
					t.Fatalf("step %d: rollback must set durable presented.pendingSync=true", step)
				}

				// Recovery frame converges bg, opacity, and starts opacity transition cleanly.
				hc.Frame()
				assertVerifyClean(t, hc)
				if !approxFloat32(bgNode.cold.dynStyle.resolved.bg.R, 0.9, 1e-3) {
					t.Fatalf("step %d: bgNode lost PaintBindings update after recovery: %+v", step, bgNode.cold.dynStyle.resolved.bg)
				}
				if !approxFloat32(opNode.opacity, 0.4, 1e-3) || opNode.flags&flagOpaque != 0 {
					t.Fatalf("step %d: opNode after recovery = (opacity=%v opaque=%v), want (0.4, false)",
						step, opNode.opacity, opNode.flags&flagOpaque != 0)
				}
				hc.Advance(100 * time.Millisecond)
				assertVerifyClean(t, hc)
				if !approxFloat32(transNode.opacity, 0.6, 0.05) {
					t.Fatalf("step %d: transNode midpoint opacity = %v, want ~0.6", step, transNode.opacity)
				}
			})
		}
	})

	t.Run("with_theme_remove_and_switch_raw_panic_recovery_no_shell_leak", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"remove", "switch"} {
			m := mode
			t.Run(m, func(t *testing.T) {
				t.Parallel()
				phase := NewState(0) // 0: DarkTheme, 1: removed or switched to custom alt theme
				altTheme := *LightTheme()
				altTheme.Accent = testRGB(0.15, 0.75, 0.25)
				paintBg := NewState(ColorAccent)
				hostRef := NewRef()
				staticChildRef := NewRef()
				paintChildRef := NewRef()

				hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
					content := Column(
						Div().Ref(staticChildRef).Style(NewStyle().Width(40).Height(20).Background(ColorAccent).Build()),
						Div().Ref(paintChildRef).Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
							Background: paintBg,
						}),
					).Ref(hostRef)
					switch phase.Get(cx) {
					case 0:
						return WithTheme(DarkTheme(), content)
					default:
						if m == "remove" {
							return content
						}
						return WithTheme(&altTheme, content)
					}
				}), true)
				hc.Settle()
				assertVerifyClean(t, hc)

				pipe := hc.pipeline()
				phase.Set(1)
				pipe.beforePublishStepHook = func(s int) {
					if s == 3 {
						panic("pre-PONR WithTheme panic")
					}
				}
				panicked := false
				func() {
					defer func() {
						if recover() != nil {
							panicked = true
						}
					}()
					hc.Frame()
				}()
				pipe.beforePublishStepHook = nil
				if !panicked {
					t.Fatal("expected pre-PONR panic on WithTheme change")
				}
				if !pipe.tree.presented.pendingSync {
					t.Fatal("rollback must set presented.pendingSync=true")
				}

				// Recovery frame sweeps stale override==nil theme shells, syncs presentedOverride,
				// and updates both static and PaintBindings descendants cleanly.
				hc.Frame()
				assertVerifyClean(t, hc)

				host := resolveNodeByRef(hc, hostRef)
				if m == "remove" {
					if host.cold != nil && host.cold.theme != nil {
						t.Fatalf("stale theme shell leaked after remove recovery: %+v", host.cold.theme)
					}
				} else {
					if host.cold == nil || host.cold.theme == nil || host.cold.theme.override == nil ||
						host.cold.theme.presentedOverride == nil || *host.cold.theme.presentedOverride != *host.cold.theme.override {
						t.Fatalf("theme presentedOverride out of sync after switch recovery: %+v", host.cold.theme)
					}
				}

				wantTheme := LightTheme()
				if m == "switch" {
					wantTheme = &altTheme
				}
				wantPrimary := ColorAccent.Resolve(wantTheme)
				paintChild := resolveNodeByRef(hc, paintChildRef)
				if paintChild.cold.dynStyle.resolved.bg != wantPrimary {
					t.Fatalf("paintChild bg = %+v, want %+v", paintChild.cold.dynStyle.resolved.bg, wantPrimary)
				}
				staticChild := resolveNodeByRef(hc, staticChildRef)
				if staticChild == nil || staticChild.flags&flagStylePresented == 0 {
					t.Fatal("staticChild must be live and presented after recovery")
				}
			})
		}
	})
}

func TestSkipPaintPreservesPaintBindingsAnimAndDelay(t *testing.T) {
	t.Parallel()

	t.Run("immediate_paint_bindings_anim_preserved_across_skipPaint", func(t *testing.T) {
		t.Parallel()
		var colAnim Animated[Color]
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Div().Ref(boxRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
			Background: &colAnim,
		}), true)
		hc.win.Run(func(cx *Cx) {
			colAnim.Set(testRGB(0.1, 0.2, 0.9))
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			colAnim.AnimateTo(cx, testRGB(0.9, 0.2, 0.1), Timing{}.Duration(200*time.Millisecond).Ease(Linear))
		})
		hc.win.pipeline.executeFramePipeline(hc.app, true)

		box := resolveNodeByRef(hc, boxRef)
		if _, ok := hc.liveTree().anim.paintIDs[box.id]; !ok {
			t.Fatal("skipPaint frame must commit PaintBindings node into tree.anim.paintIDs")
		}
		if !hc.win.animating() {
			t.Fatal("window must report animating()=true after skipPaint PaintBindings anim start")
		}

		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		got := box.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.05) || !approxFloat32(got.B, 0.5, 0.05) {
			t.Fatalf("midpoint color after skipPaint = %+v, want ~(0.5, 0.2, 0.5)", got)
		}
		hc.Advance(150 * time.Millisecond)
		assertVerifyClean(t, hc)
		got = box.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.9, 1e-3) || !approxFloat32(got.B, 0.1, 1e-3) {
			t.Fatalf("settled color = %+v, want (0.9, 0.2, 0.1)", got)
		}
	})

	t.Run("delayed_paint_bindings_anim_preserved_across_skipPaint", func(t *testing.T) {
		t.Parallel()
		var colAnim Animated[Color]
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Div().Ref(boxRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
			Background: &colAnim,
		}), true)
		hc.win.Run(func(cx *Cx) {
			colAnim.Set(testRGB(0.1, 0.2, 0.9))
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.win.Run(func(cx *Cx) {
			colAnim.AnimateTo(cx, testRGB(0.9, 0.2, 0.1), Timing{}.Delay(150*time.Millisecond).Duration(200*time.Millisecond).Ease(Linear))
		})
		hc.win.pipeline.executeFramePipeline(hc.app, true)

		box := resolveNodeByRef(hc, boxRef)
		rec, ok := hc.liveTree().anim.delayWakes[box.id]
		if !ok || rec.paintAt.IsZero() {
			t.Fatalf("skipPaint frame must commit PaintBindings delayWake, got ok=%v rec=%+v", ok, rec)
		}
		if nextAt, hasNext := hc.win.timers.peekNextAt(); !hasNext || nextAt.IsZero() {
			t.Fatal("skipPaint frame must sync internal delay wake timer")
		}

		hc.Advance(150 * time.Millisecond)
		assertVerifyClean(t, hc)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		got := box.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.05) || !approxFloat32(got.B, 0.5, 0.05) {
			t.Fatalf("delayed midpoint color after skipPaint = %+v, want ~(0.5, 0.2, 0.5)", got)
		}
	})
}

func TestInheritedTextColorTransitionFromHoverAndPaintBindingsParent(t *testing.T) {
	t.Parallel()

	t.Run("hover_parent_from_static_and_dyn_starts_child_text_transition", func(t *testing.T) {
		t.Parallel()
		parentRef := NewRef()
		childRef := NewRef()
		hc := newAnimManualHeadless(t,
			Div(
				Div(Text("hello")).Ref(childRef).Style(
					NewStyle().Width(80).Height(30).Transition(200*time.Millisecond).Ease(Linear).Build(),
				),
			).Ref(parentRef).Style(
				NewStyle().Width(100).Height(40).TextColor(testRGB(0.1, 0.1, 0.9)).
					Hover(NewStyle().TextColor(testRGB(0.9, 0.1, 0.1)).Build()).Build(),
			),
			true,
		)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Hover parent -> child inherits Red with 200ms linear transition from Blue.
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: 20,
			PositionY: 20,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		if !hc.win.animating() {
			t.Fatal("window must be animating() after hover parent changed inherited text color")
		}
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		child := resolveNodeByRef(hc, childRef)
		got := child.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("hover midpoint inherited text color = %+v, want ~(0.5, 0.1, 0.5)", got)
		}

		// Settle then leave hover -> reverse transition starts from dynStyle Red back to Blue.
		hc.Advance(150 * time.Millisecond)
		assertVerifyClean(t, hc)
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: 250,
			PositionY: 180,
		})
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		got = child.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("unhover midpoint inherited text color = %+v, want ~(0.5, 0.1, 0.5)", got)
		}
	})

	t.Run("paint_bindings_parent_starts_child_text_transition", func(t *testing.T) {
		t.Parallel()
		parentTextSig := NewState(testRGB(0.1, 0.1, 0.9))
		childRef := NewRef()
		hc := newAnimManualHeadless(t,
			Div(
				Div(Text("bound")).Ref(childRef).Style(
					NewStyle().Width(80).Height(30).Transition(200*time.Millisecond).Ease(Linear).Build(),
				),
			).Style(NewStyle().Width(100).Height(40).Build()).Paint(PaintBindings{
				TextColor: parentTextSig,
			}),
			true,
		)
		hc.Settle()
		assertVerifyClean(t, hc)

		parentTextSig.Set(testRGB(0.9, 0.1, 0.1))
		hc.Frame()
		assertVerifyClean(t, hc)
		if !hc.win.animating() {
			t.Fatal("window must be animating() after PaintBindings parent changed inherited text color")
		}
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		child := resolveNodeByRef(hc, childRef)
		got := child.cold.dynStyle.resolved.textColor
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("PaintBindings midpoint inherited text color = %+v, want ~(0.5, 0.1, 0.5)", got)
		}
	})

	t.Run("first_dyn_ancestor_reads_declared_style_and_chain_raw_text_color", func(t *testing.T) {
		t.Parallel()
		blue := testRGB(0.1, 0.2, 0.9)
		green := testRGB(0.1, 0.8, 0.2)
		red := testRGB(0.9, 0.1, 0.1)

		app := NewApp()
		tree := newTreeStore(app)
		tx := &styleFrameTx{active: true, dynIndex: make(map[NodeID]int)}
		tree.styleTx = tx

		// 1) declaredStyle node newly creating dynStyle this frame (!hadDyn) must skip fresh dynStyle Red and read declared Blue.
		nDecl := tree.arena.alloc()
		nDecl.declaredStyle = NewStyle().TextColor(blue).Build()
		tx.ensureDynEntry(nDecl)
		dynDecl := nDecl.ensureDynStyle()
		dynDecl.hasResolved = true
		dynDecl.hasRawTextColor = true
		dynDecl.lastRawTextColor = red
		if got, ok := nodePresentedRawTextColor(tree, nDecl); !ok || got != blue {
			t.Fatalf("declaredStyle !hadDyn = (%+v, %v), want (%+v, true)", got, ok, blue)
		}

		// 2) single-link styleChain !hadDyn returns single-link raw text color.
		nSingle := tree.arena.alloc()
		nSingle.ensureCold().styleChain = styleChain{s0: NewStyle().TextColor(green).Build().spec}
		tx.ensureDynEntry(nSingle)
		if got, ok := nodePresentedRawTextColor(tree, nSingle); !ok || got != green {
			t.Fatalf("single-link styleChain !hadDyn = (%+v, %v), want (%+v, true)", got, ok, green)
		}

		// 3) multi-link styleChain !hadDyn folds chain and returns merged raw text color.
		nMulti := tree.arena.alloc()
		nMulti.ensureCold().styleChain = styleChain{
			s0: NewStyle().Width(20).Build().spec,
			s1: NewStyle().TextColor(blue).Build().spec,
		}
		tx.ensureDynEntry(nMulti)
		if got, ok := nodePresentedRawTextColor(tree, nMulti); !ok || got != blue {
			t.Fatalf("multi-link styleChain !hadDyn = (%+v, %v), want (%+v, true)", got, ok, blue)
		}

		// 4) styleChain without TextColor returns (_, false) so traversal continues to grandparent.
		nNone := tree.arena.alloc()
		nNone.ensureCold().styleChain = styleChain{s0: NewStyle().Width(20).Build().spec}
		nNone.parentPtr = nDecl
		tx.ensureDynEntry(nNone)
		nChild := tree.arena.alloc()
		nChild.parentPtr = nNone
		if got := nodePresentedInheritedRawTextColor(tree, nChild); got != blue {
			t.Fatalf("grandparent fallback through !hadDyn ancestor = %+v, want %+v", got, blue)
		}
	})
}

func TestUnwindPresentFailureSyncsLayer1DelayWakeTimer(t *testing.T) {
	t.Parallel()
	var delayAnim Animated[float32]
	trigger := NewState(false)
	var latest float32

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		if trigger.Get(cx) {
			delayAnim.AnimateTo(cx, 100, Timing{}.Delay(120*time.Millisecond).Duration(100*time.Millisecond).Ease(Linear))
		}
		latest = delayAnim.Value(cx)
		return Div().Style(NewStyle().Width(40 + latest*0.1).Height(20).Build())
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	// Trigger Phase 1 Layer-1 delayWake, then abort pre-PONR at step 2.
	pipe := hc.pipeline()
	trigger.Set(true)
	pipe.beforePublishStepHook = func(s int) {
		if s == 2 {
			panic("pre-PONR panic after Phase 1 delayWake")
		}
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hc.Frame()
	}()
	pipe.beforePublishStepHook = nil
	if !panicked {
		t.Fatal("expected pre-PONR panic at step 2")
	}

	// Unwind must reconcile animating state & sync the internal delay wake timer so it never stalls.
	if nextAt, hasNext := hc.win.timers.peekNextAt(); !hasNext || nextAt.IsZero() {
		t.Fatal("unwindPresentFailure must sync delay wake timer for Layer-1 delayWakes")
	}
	hc.Advance(120 * time.Millisecond)
	assertVerifyClean(t, hc)
	hc.Advance(50 * time.Millisecond)
	assertVerifyClean(t, hc)
	if !approxFloat32(latest, 50, 5) {
		t.Fatalf("delayed animation after unwind recovery = %v, want ~50", latest)
	}
}

func TestStyleTransitionSameFramePhase2RestartPreservesScaleTransition(t *testing.T) {
	t.Parallel()

	t.Run("phase2_restart_preserves_ancestor_hover_scale_transition_midpoint", func(t *testing.T) {
		t.Parallel()
		panicChild := NewState(false)
		parentRef := NewRef()
		panicOpacity := NewComputed(func(rc ReadContext) float32 {
			if panicChild.Get(rc) {
				panic("phase2 paintBindings failure triggering same-frame restart")
			}
			return 1
		})

		hc := newAnimManualHeadless(t,
			Div(
				ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(60).Height(30).Build()).Paint(PaintBindings{
							Opacity: panicOpacity,
						})
					},
					func(_ error, _ func()) Element {
						// Include empty Overlay so ErrorBoundary triggers a full same-frame restart through Phase 2.
						return Column(
							Div().ID("p2-fb").Style(NewStyle().Width(60).Height(30).Build()),
							Overlay(OverlaySpec{}),
						)
					},
				),
			).Ref(parentRef).Style(
				NewStyle().Width(100).Height(50).
					ScaleEffect(1.0).
					Transition(200*time.Millisecond).Ease(Linear).
					Hover(NewStyle().ScaleEffect(2.0).Build()).Build(),
			),
			true,
			withVerifyIncremental(true),
		)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Same frame: hover parent (starts 1.0 -> 2.0 scale transition) AND trigger Phase 2 ErrorBoundary restart.
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: 20,
			PositionY: 20,
		})
		panicChild.Set(true)
		hc.Frame()
		if err := hc.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("same-frame Phase 2 restart Oracle error: %v", err)
		}

		parent := resolveNodeByRef(hc, parentRef)
		if !parent.cold.dynStyle.hasEffOverride || !approxFloat32(parent.cold.dynStyle.effScale, 1.0, 1e-3) {
			t.Fatalf("post-restart frame 0 must preserve transition start 1.0, got hasEff=%v scale=%v",
				parent.cold.dynStyle.hasEffOverride, parent.cold.dynStyle.effScale)
		}
		if parent.cold.anim == nil || parent.cold.anim.channels[animChScale].phase == animSettled {
			t.Fatal("post-restart parent must keep active scale transition channel")
		}

		// Advance 100ms (exact midpoint of 200ms linear 1.0 -> 2.0): must be 1.5 with Oracle clean.
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		if !approxFloat32(parent.cold.dynStyle.effScale, 1.5, 0.05) {
			t.Fatalf("midpoint scale after Phase 2 restart = %v, want 1.5", parent.cold.dynStyle.effScale)
		}
	})

	t.Run("phase2_restart_clears_abandoned_pass1_anim_entry_when_hidden_or_no_transition", func(t *testing.T) {
		t.Parallel()
		// Exercise blind spot A: pass 1 creates tx.animEntry on a node, then pass 2 restart
		// transitions it to hidden / no-transition -> stageAnimClear must clear the stale tx entry.
		mode := NewState(0)
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			m := mode.Get(cx)
			sb := NewStyle().Width(50).Height(30).Background(testRGB(0.2, 0.2, 0.8)).Transition(200 * time.Millisecond).Ease(Linear)
			if m == 1 {
				sb = NewStyle().Width(50).Height(30).Background(testRGB(0.8, 0.2, 0.2)).Transition(200 * time.Millisecond).Ease(Linear)
			}
			return Div().Ref(boxRef).Style(sb.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// White-box multi-pass restart check on the same active styleTx: pass 1 stages an anim entry,
		// pass 2 switches node to DisplayNone / zero-transition before B.4 commit -> zero ghost cold.anim.
		pipe := hc.pipeline()
		box := resolveNodeByRef(hc, boxRef)
		pipe.beginStyleAnimTx()
		pipe.styleTx.ensureDynEntry(box)
		e := pipe.styleTx.upsertAnimEntry(box)
		*e = animTxEntry{
			id:          box.id,
			node:        box,
			hasNextAnim: true,
			moving:      true,
		}
		if !pipe.styleTx.hasAnimEntry(box.id) {
			t.Fatal("expected staged anim entry after pass 1")
		}
		// Pass 2: style without Transition (and prevAnim == nil) must call stageAnimClear to wipe pass 1 entry.
		box.declaredStyle = NewStyle().Width(50).Height(30).Background(testRGB(0.8, 0.2, 0.2)).Build()
		if box.cold != nil {
			box.cold.styleChain = styleChain{}
		}
		pipe.runStylePhase(pipe.tree.rootNode(), LightTheme(), LayoutDirectionLeftToRight, true)
		pipe.finalizePresentedStyleTx(pipe.tree.rootNode(), false, LightTheme())
		pipe.clearStyleAnimTx()
		if box.cold != nil && box.cold.anim != nil {
			t.Fatalf("stale pass-1 tx.animEntry leaked into cold.anim after pass-2 clear: %+v", box.cold.anim)
		}
	})
}

func TestSkipPaintPreservesHoverScaleTransitionAndDescendantTextTransition(t *testing.T) {
	t.Parallel()

	for _, skipFrames := range []int{1, 2} {
		nSkips := skipFrames
		t.Run("skip_frames_"+string(rune('0'+nSkips)), func(t *testing.T) {
			t.Parallel()
			parentRef := NewRef()
			textHostRef := NewRef()
			childRef := NewRef()
			addNewNode := NewState(false)
			newRef := NewRef()

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				var extra Element
				if addNewNode.Get(cx) {
					extra = Div().Ref(newRef).Style(
						NewStyle().Width(30).Height(20).Background(testRGB(0.2, 0.8, 0.2)).
							Transition(200 * time.Millisecond).Ease(Linear).Build(),
					)
				}
				return Column(
					Div(
						Div(
							Div(Text("child")).Ref(childRef).Style(
								NewStyle().Width(60).Height(24).Transition(200*time.Millisecond).Ease(Linear).Build(),
							),
						).Ref(textHostRef).Style(
							NewStyle().Width(80).Height(32).
								TextColor(testRGB(0.1, 0.1, 0.9)).
								Hover(NewStyle().TextColor(testRGB(0.9, 0.1, 0.1)).Build()).Build(),
						),
					).Ref(parentRef).Style(
						NewStyle().Width(100).Height(40).
							ScaleEffect(1.0).
							Transition(200*time.Millisecond).Ease(Linear).
							Hover(NewStyle().ScaleEffect(2.0).Build()).Build(),
					),
					extra,
				)
			}), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			// Hover parent + textHost + mount unpresented new node, then execute 1 or 2 consecutive skipPaint frames.
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseMove,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				PointerID: int(MousePointerID),
				PositionX: 20,
				PositionY: 20,
			})
			addNewNode.Set(true)
			for i := range nSkips {
				if i == 1 {
					// Second skipPaint touches style dirty again; must NOT overwrite original presented baseline in prevMap!
					hc.liveTree().markDirty(resolveNodeByRef(hc, parentRef), dirtyStyle)
					hc.liveTree().markDirty(resolveNodeByRef(hc, textHostRef), dirtyStyle)
					hc.liveTree().markDirty(resolveNodeByRef(hc, childRef), dirtyStyle)
				}
				hc.win.pipeline.executeFramePipeline(hc.app, true)
			}

			parent := resolveNodeByRef(hc, parentRef)
			textHost := resolveNodeByRef(hc, textHostRef)
			child := resolveNodeByRef(hc, childRef)
			newNode := resolveNodeByRef(hc, newRef)
			if _, ok := hc.liveTree().presented.prevMap[parent.id]; !ok {
				t.Fatal("skipPaint must promote presented hover parent snapshot into prevMap")
			}
			if _, ok := hc.liveTree().presented.prevMap[textHost.id]; !ok {
				t.Fatal("skipPaint must promote presented hover textHost snapshot into prevMap")
			}
			if _, ok := hc.liveTree().presented.prevMap[child.id]; !ok {
				t.Fatal("skipPaint must promote presented descendant snapshot into prevMap")
			}
			if _, ok := hc.liveTree().presented.prevMap[newNode.id]; ok {
				t.Fatal("unpresented new node must NOT be promoted into prevMap")
			}

			// First visible frame after skipPaint starts transitions cleanly from pre-skipPaint presented baseline.
			hc.Frame()
			assertVerifyClean(t, hc)
			if newNode.cold != nil && newNode.cold.anim != nil {
				t.Fatal("newly mounted node must not spuriously start a transition")
			}
			hc.Advance(100 * time.Millisecond)
			assertVerifyClean(t, hc)
			if !parent.cold.dynStyle.hasEffOverride || !approxFloat32(parent.cold.dynStyle.effScale, 1.5, 0.06) {
				t.Fatalf("parent hover scale midpoint after %d skipPaint(s) = (%v, %v), want (true, ~1.5)",
					nSkips, parent.cold.dynStyle.hasEffOverride, parent.cold.dynStyle.effScale)
			}
			gotText := child.cold.dynStyle.resolved.textColor
			if !approxFloat32(gotText.R, 0.5, 0.06) || !approxFloat32(gotText.B, 0.5, 0.06) {
				t.Fatalf("child inherited text midpoint after %d skipPaint(s) = %+v, want ~(0.5, 0.1, 0.5)", nSkips, gotText)
			}
		})
	}

	t.Run("active_parent_text_transition_does_not_leak_logical_target_to_transitioning_child", func(t *testing.T) {
		t.Parallel()
		parentRef := NewRef()
		childRef := NewRef()
		textRef := NewRef()
		childPad := NewState(float32(2))

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div(Text("child").Ref(textRef)).Ref(childRef).Style(
					NewStyle().Width(60).Height(24).Padding(childPad.Get(cx)).
						Transition(200 * time.Millisecond).Ease(Linear).Build(),
				),
			).Ref(parentRef).Style(
				NewStyle().Width(100).Height(40).
					TextColor(testRGB(0.1, 0.1, 0.9)).
					Delay(100 * time.Millisecond).
					Transition(200 * time.Millisecond).Ease(Linear).
					Hover(NewStyle().TextColor(testRGB(0.9, 0.1, 0.1)).Build()).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Hover starts a delayed parent text transition: presented color stays Blue during delay,
		// while logical lastRawTextColor is Red. Both idle oracle and child-only dirtyStyle
		// (reuseNodeStyleCtx on clean parent) must observe presented Blue, never logical Red.
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseMove,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			PointerID: int(MousePointerID),
			PositionX: 20,
			PositionY: 20,
		})
		hc.Frame()
		assertVerifyClean(t, hc)
		child := resolveNodeByRef(hc, childRef)
		if child.cold != nil && child.cold.anim != nil {
			t.Fatal("child must not start spurious reverse transition while parent text transition is at t=0")
		}

		// During parent's 100ms delay, mutate only child padding so parent takes reuseNodeStyleCtx fast path.
		hc.Advance(40 * time.Millisecond)
		childPad.Set(8)
		hc.Frame()
		assertVerifyClean(t, hc)
		txt := resolveNodeByRef(hc, textRef)
		got := txt.cold.text.color
		if !approxFloat32(got.R, 0.1, 0.02) || !approxFloat32(got.B, 0.9, 0.02) {
			t.Fatalf("child text during parent delay = %+v, want presented Blue ~(0.1, 0.1, 0.9)", got)
		}
		if child.cold != nil && child.cold.anim != nil {
			t.Fatal("child must not start spurious transition from parent logical Red during parent delay")
		}
	})
}

func TestInheritFromCleanNodeRespectsStagedTextAnimOnFallbackRestart(t *testing.T) {
	t.Parallel()

	t.Run("direction_a_settle_frame_fallback_inherits_final_color_not_zero_alpha", func(t *testing.T) {
		t.Parallel()
		targetRed := NewState(false)
		boom := NewState(false)
		fbTextRef := NewRef()
		parentRef := NewRef()
		blue := testRGB(0.1, 0.2, 0.9)
		red := testRGB(0.9, 0.1, 0.1)

		hc := newTestCore(t, Func(func(cx *Cx) Element {
			gpColor := blue
			if targetRed.Get(cx) {
				gpColor = red
			}
			shouldBoom := boom.Get(cx)
			return Div(
				Div(
					ErrorBoundary(
						func(*Cx) Element {
							return Canvas(func(p *Painter) {
								if shouldBoom {
									panic("phase4 paint boom on settle frame")
								}
								p.FillRect(0, 0, 10, 10, testRGB(0.3, 0.3, 0.3))
							}).Style(NewStyle().Width(40).Height(20).Build())
						},
						func(_ error, _ func()) Element {
							return Div(Text("fallback").Ref(fbTextRef)).Style(NewStyle().Width(60).Height(20).Build())
						},
					),
				).Ref(parentRef).Style(
					// No own TextColor: transitions inherited TextColor, so on the settle frame
					// resolved.textColor is zero while pre-frame n.cold.anim is still active.
					NewStyle().Width(80).Height(30).Transition(200 * time.Millisecond).Ease(Linear).Build(),
				),
			).Style(NewStyle().Width(100).Height(40).TextColor(gpColor).Build())
		}), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start inherited text transition Blue -> Red on parent.
		targetRed.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		parent := resolveNodeByRef(hc, parentRef)
		if parent.cold == nil || parent.cold.anim == nil || parent.cold.anim.channels[animChText].phase == animSettled {
			t.Fatal("expected active animChText on parent before settle frame")
		}

		// On exact settle frame (t=200ms), trigger Phase 4 Canvas panic so ErrorBoundary
		// restarts Phase 2 through inheritFromCleanNode on clean parent while styleTx is active.
		boom.Set(true)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		fbText := resolveNodeByRef(hc, fbTextRef)
		got := fbText.cold.text.color
		if got.A < 0.99 || !approxFloat32(got.R, 0.9, 0.02) || !approxFloat32(got.B, 0.1, 0.02) {
			t.Fatalf("Direction A fallback text color = %+v, want settled Red ~(0.9, 0.1, 0.1, 1.0)", got)
		}
	})

	t.Run("direction_b_delayed_start_frame_fallback_preserves_start_color", func(t *testing.T) {
		t.Parallel()
		targetBlue := NewState(false)
		boom := NewState(false)
		fbTextRef := NewRef()
		red := testRGB(0.9, 0.1, 0.1)
		blue := testRGB(0.1, 0.2, 0.9)

		hc := newTestCore(t, Func(func(cx *Cx) Element {
			c := red
			if targetBlue.Get(cx) {
				c = blue
			}
			shouldBoom := boom.Get(cx)
			return Div(
				ErrorBoundary(
					func(*Cx) Element {
						return Canvas(func(p *Painter) {
							if shouldBoom {
								panic("phase4 paint boom on delayed start frame")
							}
							p.FillRect(0, 0, 10, 10, testRGB(0.3, 0.3, 0.3))
						}).Style(NewStyle().Width(40).Height(20).Build())
					},
					func(_ error, _ func()) Element {
						return Div(Text("fallback").Ref(fbTextRef)).Style(NewStyle().Width(60).Height(20).Build())
					},
				),
			).Style(
				NewStyle().Width(100).Height(40).TextColor(c).
					Delay(100 * time.Millisecond).
					Transition(200 * time.Millisecond).Ease(Linear).Build(),
			)
		}), withSize(320, 200), withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start delayed Red -> Blue text transition and trigger Phase 4 Canvas panic in the same frame:
		// pre-frame n.cold.anim is nil, while staged tx.animEntries has active animChText.
		targetBlue.Set(true)
		boom.Set(true)
		hc.Frame()
		if err := hc.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("Direction B fallback frame Oracle error: %v", err)
		}
		hc.Settle()
		assertVerifyClean(t, hc)

		fbText := resolveNodeByRef(hc, fbTextRef)
		got := fbText.cold.text.color
		if !approxFloat32(got.R, 0.9, 0.02) || !approxFloat32(got.B, 0.1, 0.02) {
			t.Fatalf("Direction B fallback text color = %+v, want delayed start Red ~(0.9, 0.1, 0.1)", got)
		}
	})
}

func TestStyleTransitionOnThemeScopeNodeUsesOwnPresentedTheme(t *testing.T) {
	t.Parallel()

	t.Run("semantic_color_and_padding_only_on_WithTheme_host_no_flash", func(t *testing.T) {
		t.Parallel()
		dark := *DarkTheme()
		dark.Accent = testRGB(0.1, 0.8, 0.2)
		dark.Danger = testRGB(0.9, 0.1, 0.1)

		step := NewState(0) // 0: Accent pad=4, 1: Accent pad=12 (no color change!), 2: Danger pad=12
		hostRef := NewRef()
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			st := step.Get(cx)
			bg := ColorAccent
			pad := float32(4)
			if st >= 1 {
				pad = 12
			}
			if st >= 2 {
				bg = ColorDanger
			}
			return WithTheme(&dark, Div().Ref(hostRef).Style(
				NewStyle().Width(80).Height(30).Padding(pad).Background(bg).
					Transition(200*time.Millisecond).Ease(Linear).Build(),
			))
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Step 1: Padding-only change on WithTheme(dark) host must NOT flash/start bg transition from LightTheme!
		step.Set(1)
		hc.Frame()
		assertVerifyClean(t, hc)
		host := resolveNodeByRef(hc, hostRef)
		if host.cold != nil && host.cold.anim != nil && host.cold.anim.channels[animChBg].phase != animSettled {
			t.Fatal("padding-only change on WithTheme host spuriously triggered bg transition from parent LightTheme")
		}

		// Step 2: ColorAccent -> ColorDanger must interpolate from dark.Accent (0.1,0.8,0.2) to dark.Danger (0.9,0.1,0.1).
		step.Set(2)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		got := host.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.G, 0.45, 0.06) {
			t.Fatalf("WithTheme host semantic bg midpoint = %+v, want ~(0.5, 0.45, 0.15)", got)
		}
	})

	t.Run("globalKey_migration_across_theme_scopes_uses_self_presented_theme", func(t *testing.T) {
		t.Parallel()
		darkA := *DarkTheme()
		darkA.Accent = testRGB(0.1, 0.2, 0.9)
		darkB := *DarkTheme()
		darkB.Accent = testRGB(0.9, 0.2, 0.1)

		gk := NewGlobalKey()
		nodeRef := NewRef()
		inSecond := NewState(false)
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			box := WithTheme(&darkA, Div().GlobalKey(gk).Ref(nodeRef).Style(
				NewStyle().Width(50).Height(20).Background(ColorAccent).
					Transition(200*time.Millisecond).Ease(Linear).Build(),
			))
			if inSecond.Get(cx) {
				box = WithTheme(&darkB, Div().GlobalKey(gk).Ref(nodeRef).Style(
					NewStyle().Width(50).Height(20).Background(ColorAccent).
						Transition(200*time.Millisecond).Ease(Linear).Build(),
				))
				return Column(Div(), Div(box))
			}
			return Column(Div(box), Div())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		inSecond.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		n := resolveNodeByRef(hc, nodeRef)
		got := n.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("GlobalKey migrated WithTheme host bg midpoint = %+v, want ~(0.5, 0.2, 0.5)", got)
		}
	})
}

func TestGlobalKeyContainerMigrationAcrossWithThemePreservesDescendantTransitions(t *testing.T) {
	t.Parallel()
	gk := NewGlobalKey()
	descRef := NewRef()
	inLight := NewState(false)
	dark := DarkTheme()
	light := LightTheme()

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		container := Div(
			Div(Text("desc")).Ref(descRef).Style(
				NewStyle().Width(80).Height(30).
					Elevation(ElevationFloating).
					Transition(100 * time.Millisecond).Ease(Linear).Build(),
			),
		).GlobalKey(gk).Style(NewStyle().Width(100).Height(40).Build())
		if inLight.Get(cx) {
			return Column(
				WithTheme(dark, Div()),
				WithTheme(light, Div(container)),
			)
		}
		return Column(
			WithTheme(dark, Div(container)),
			WithTheme(light, Div()),
		)
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	desc := resolveNodeByRef(hc, descRef)
	darkElevBg := resolveElevation(&desc.cold.dynStyle.resolved, dark).bg
	lightElevBg := resolveElevation(&desc.cold.dynStyle.resolved, light).bg
	darkText := ColorText.Resolve(dark)
	lightText := ColorText.Resolve(light)

	// Migrate container from WithTheme(DarkTheme) to WithTheme(LightTheme).
	inLight.Set(true)
	hc.Frame()
	assertVerifyClean(t, hc)

	// At t=50ms (midpoint of 100ms Linear), both inherited ColorText and Elevation surface bg must be mid-transition.
	hc.Advance(50 * time.Millisecond)
	assertVerifyClean(t, hc)
	if desc.cold == nil || desc.cold.anim == nil ||
		desc.cold.anim.channels[animChBg].phase == animSettled || desc.cold.anim.channels[animChText].phase == animSettled {
		t.Fatalf("expected active bg and text transitions on migrated descendant, got anim=%+v", desc.cold.anim)
	}
	wantBgR := (darkElevBg.R + lightElevBg.R) * 0.5
	wantTextR := (darkText.R + lightText.R) * 0.5
	gotBg := desc.cold.dynStyle.resolved.bg
	gotText := desc.cold.dynStyle.resolved.textColor
	if !approxFloat32(gotBg.R, wantBgR, 0.06) {
		t.Fatalf("migrated descendant Elevation bg midpoint = %+v, want R~%v (dark=%v light=%v)", gotBg, wantBgR, darkElevBg.R, lightElevBg.R)
	}
	if !approxFloat32(gotText.R, wantTextR, 0.06) {
		t.Fatalf("migrated descendant inherited ColorText midpoint = %+v, want R~%v (dark=%v light=%v)", gotText, wantTextR, darkText.R, lightText.R)
	}
}

func TestSkipPaintPureLayoutCollapseRestoresAnimTarget(t *testing.T) {
	t.Parallel()
	startAnim := NewState(false)
	activeRef := NewRef()
	delayedRef := NewRef()
	btnRef := NewRef()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)
	green := testRGB(0.1, 0.8, 0.2)

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		activeBg := blue
		delayedBg := blue
		if startAnim.Get(cx) {
			activeBg = red
			delayedBg = green
		}
		return Column(
			Div().Ref(btnRef).Style(
				NewStyle().Width(40).Height(20).Background(blue).
					Active(NewStyle().Background(red).Build()).Build(),
			),
			OverflowRow(OverflowRowSpec{
				Items: []OverflowItemSpec{
					{
						Priority: 10,
						Child:    Div().Style(NewStyle().Width(100).Height(30).Build()),
					},
					{
						Priority: 2,
						Child: Div().Ref(activeRef).Style(
							NewStyle().Width(80).Height(30).Background(activeBg).
								Transition(200 * time.Millisecond).Ease(Linear).Build(),
						),
					},
					{
						Priority: 1,
						Child: Div().Ref(delayedRef).Style(
							NewStyle().Width(80).Height(30).Background(delayedBg).
								Delay(150 * time.Millisecond).
								Transition(200 * time.Millisecond).Ease(Linear).Build(),
						),
					},
				},
			}).Style(NewStyle().Height(30).Build()),
		)
	}), true, withVerifyIncremental(true))
	hc.Resize(320, 120, 1)
	hc.Settle()
	assertVerifyClean(t, hc)

	// Start both an active transition and a delayed transition, then advance 60ms so activeRef is mid-flight
	// and delayedRef is still in Delay.
	startAnim.Set(true)
	hc.Frame()
	assertVerifyClean(t, hc)
	hc.Advance(60 * time.Millisecond)
	assertVerifyClean(t, hc)

	activeNode := resolveNodeByRef(hc, activeRef)
	delayedNode := resolveNodeByRef(hc, delayedRef)
	if activeNode.cold == nil || activeNode.cold.anim == nil || delayedNode.cold == nil || delayedNode.cold.anim == nil {
		t.Fatal("expected both active and delayed transitions live before skipPaint resize collapse")
	}

	// Shrink viewport width without painting and trigger a discrete input skipPaint flush
	// (also dirtying btnRef via Active state so presentedNodes covers both inDyn and !inDyn paths).
	pipe := hc.pipeline()
	pipe.viewWidth = 110
	pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
	c0 := hc.Counters()
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(PointerButtonPrimary),
		PointerID: int(MousePointerID),
		PositionX: 10,
		PositionY: 10,
	})
	c1 := hc.Counters()
	if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
		t.Fatalf("expected pure-layout skipPaint discrete input flush: %+v -> %+v", c0, c1)
	}
	if err := hc.pipeline().lastVerifyErr; err != nil {
		t.Fatalf("skipPaint incremental verification failed: %v", err)
	}
	if activeNode.flags&flagHidden == 0 || delayedNode.flags&flagHidden == 0 {
		t.Fatal("expected both OverflowRow items collapsed by skipPaint layout")
	}

	// Full non-skipPaint Frame at the SAME now must restore targets, clear zombie cold.anim and anim clock slots, and match Oracle.
	hc.Frame()
	assertVerifyClean(t, hc)
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after skipPaint pure-layout collapse failed: %v", err)
	}
	if activeNode.cold.anim != nil || delayedNode.cold.anim != nil {
		t.Fatalf("expected zombie nodeAnimCold cleared after collapse frame: active=%+v delayed=%+v",
			activeNode.cold.anim, delayedNode.cold.anim)
	}
	tree := hc.liveTree()
	if _, ok := tree.anim.transitionIDs[activeNode.id]; ok {
		t.Fatal("activeNode must be cleared from anim.transitionIDs")
	}
	if _, ok := tree.anim.transitionIDs[delayedNode.id]; ok {
		t.Fatal("delayedNode must be cleared from anim.transitionIDs")
	}
	if _, ok := tree.anim.delayWakes[activeNode.id]; ok {
		t.Fatal("activeNode must be cleared from anim.delayWakes")
	}
	if _, ok := tree.anim.delayWakes[delayedNode.id]; ok {
		t.Fatal("delayedNode must be cleared from anim.delayWakes")
	}

	// Unfolding via Resize must render target colors (Red / Green), never mid-flight/pre-delay values.
	hc.Resize(320, 120, 1)
	assertVerifyClean(t, hc)
	gotActive := activeNode.cold.dynStyle.resolved.bg
	gotDelayed := delayedNode.cold.dynStyle.resolved.bg
	if !approxFloat32(gotActive.R, 0.9, 0.02) || !approxFloat32(gotActive.B, 0.1, 0.02) {
		t.Fatalf("unfolded active item bg = %+v, want target Red ~(0.9, 0.1, 0.1)", gotActive)
	}
	if !approxFloat32(gotDelayed.G, 0.8, 0.02) || !approxFloat32(gotDelayed.B, 0.2, 0.02) {
		t.Fatalf("unfolded delayed item bg = %+v, want target Green ~(0.1, 0.8, 0.2)", gotDelayed)
	}

	t.Run("narrow_skipPaint_collapse_then_wide_visible_unfold_keeps_midflight", func(t *testing.T) {
		t.Parallel()
		start := NewState(false)
		itemRef := NewRef()
		red := testRGB(0.9, 0.1, 0.1)
		blue := testRGB(0.1, 0.2, 0.9)
		subHC := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			bg := blue
			if start.Get(cx) {
				bg = red
			}
			return Column(
				Div().Style(NewStyle().Width(60).Height(30).Active(NewStyle().Background(red).Build()).Build()),
				OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child:    Div().Style(NewStyle().Width(90).Height(30).Build()),
						},
						{
							Priority: 1,
							Child: Div().Ref(itemRef).Style(
								NewStyle().Width(90).Height(30).Background(bg).
									Transition(200 * time.Millisecond).Ease(Linear).Build(),
							),
						},
					},
				}).Style(NewStyle().Height(30).Build()),
			)
		}), true, withVerifyIncremental(true))
		subHC.Resize(320, 120, 1)
		subHC.Settle()
		assertVerifyClean(t, subHC)

		start.Set(true)
		subHC.Frame()
		subHC.Advance(60 * time.Millisecond)
		assertVerifyClean(t, subHC)

		itemNode := resolveNodeByRef(subHC, itemRef)
		subPipe := subHC.pipeline()
		subPipe.viewWidth = 110
		subPipe.tree.markDirty(subPipe.tree.rootNode(), dirtyLayout)
		c0 := subHC.Counters()
		subHC.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		c1 := subHC.Counters()
		if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
			t.Fatalf("expected narrow skipPaint flush: %+v -> %+v", c0, c1)
		}
		if err := subHC.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("narrow skipPaint verification failed: %v", err)
		}
		if itemNode.flags&flagCollapsed == 0 {
			t.Fatal("expected item collapsed by narrow skipPaint")
		}

		subPipe.viewWidth = 320
		subPipe.tree.markDirty(subPipe.tree.rootNode(), dirtyLayout)
		subPipe.now = subPipe.now.Add(40 * time.Millisecond)
		subHC.Frame()
		assertVerifyClean(t, subHC)
		if itemNode.flags&flagHidden != 0 {
			t.Fatal("expected item unfolded on wide visible frame")
		}
		if itemNode.cold == nil || itemNode.cold.anim == nil || itemNode.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected bg transition to stay active mid-flight after skipPaint collapse + wide unfold, got anim=%+v", itemNode.cold.anim)
		}
		got := itemNode.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("unfolded midpoint bg = %+v, want ~(0.5, 0.15, 0.5)", got)
		}
	})

	t.Run("two_consecutive_narrow_skipPaint_with_clock_advance", func(t *testing.T) {
		t.Parallel()
		start := NewState(false)
		itemRef := NewRef()
		red := testRGB(0.9, 0.1, 0.1)
		blue := testRGB(0.1, 0.2, 0.9)
		subHC := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			bg := blue
			if start.Get(cx) {
				bg = red
			}
			return Column(
				Div().Style(NewStyle().Width(60).Height(30).Active(NewStyle().Background(red).Build()).Build()),
				OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child:    Div().Style(NewStyle().Width(90).Height(30).Build()),
						},
						{
							Priority: 1,
							Child: Div().Ref(itemRef).Style(
								NewStyle().Width(90).Height(30).Background(bg).
									Transition(200 * time.Millisecond).Ease(Linear).Build(),
							),
						},
					},
				}).Style(NewStyle().Height(30).Build()),
			)
		}), true, withVerifyIncremental(true))
		subHC.Resize(320, 120, 1)
		subHC.Settle()
		assertVerifyClean(t, subHC)

		start.Set(true)
		subHC.Frame()
		subHC.Advance(50 * time.Millisecond)
		assertVerifyClean(t, subHC)

		itemNode := resolveNodeByRef(subHC, itemRef)
		subPipe := subHC.pipeline()
		subPipe.viewWidth = 110
		subPipe.tree.markDirty(subPipe.tree.rootNode(), dirtyLayout)
		c0 := subHC.Counters()
		subHC.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		c1 := subHC.Counters()
		if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
			t.Fatalf("expected first narrow skipPaint flush: %+v -> %+v", c0, c1)
		}
		if err := subHC.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("first narrow skipPaint verification failed: %v", err)
		}

		subPipe.now = subPipe.now.Add(50 * time.Millisecond)
		subPipe.tree.markDirty(subPipe.tree.rootNode(), dirtyLayout)
		c2 := subHC.Counters()
		subHC.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		c3 := subHC.Counters()
		if c3.Layouts != c2.Layouts+1 || c3.Paints != c2.Paints {
			t.Fatalf("expected second narrow skipPaint flush: %+v -> %+v", c2, c3)
		}
		if err := subHC.pipeline().lastVerifyErr; err != nil {
			t.Fatalf("second narrow skipPaint verification failed: %v", err)
		}
		if itemNode.flags&flagCollapsed == 0 {
			t.Fatal("expected item still collapsed after second narrow skipPaint")
		}

		subPipe.viewWidth = 320
		subPipe.tree.markDirty(subPipe.tree.rootNode(), dirtyLayout)
		subHC.Frame()
		assertVerifyClean(t, subHC)
		if itemNode.cold == nil || itemNode.cold.anim == nil || itemNode.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected transition still active mid-flight after consecutive narrow skipPaint + unfold, got anim=%+v", itemNode.cold.anim)
		}
		got := itemNode.cold.dynStyle.resolved.bg
		if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
			t.Fatalf("midpoint bg after two narrow skipPaint = %+v, want ~(0.5, 0.15, 0.5)", got)
		}
	})
}

func TestCollapsedDynamicChildUnderVisibleTextTransitionAncestor(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)

	t.Run("hover_dynamic_child_pure_resize_collapse_matches_oracle", func(t *testing.T) {
		t.Parallel()
		targetBlue := NewState(false)
		itemRef := NewRef()
		itemTextRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			c := red
			if targetBlue.Get(cx) {
				c = blue
			}
			return Column(
				OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child:    Div().Style(NewStyle().Width(100).Height(30).Build()),
						},
						{
							Priority: 1,
							Child: Div(Text("hover-item").Ref(itemTextRef)).Ref(itemRef).Style(
								NewStyle().Width(80).Height(30).
									Hover(NewStyle().Background(testRGB(0.2, 0.2, 0.2)).Build()).Build(),
							),
						},
					},
				}).Style(NewStyle().Height(30).Build()),
			).Style(
				NewStyle().TextColor(c).
					Delay(100 * time.Millisecond).
					Transition(200 * time.Millisecond).Ease(Linear).Build(),
			)
		}), true)
		hc.Resize(300, 80, 1)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start delayed Red -> Blue text transition on visible ancestor.
		targetBlue.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(30 * time.Millisecond)
		assertVerifyClean(t, hc)

		// Pure-Resize collapses .Hover non-transition dynamic child while ancestor is still visible and in Delay.
		hc.Resize(110, 80, 1)
		assertVerifyClean(t, hc)
		if resolveNodeByRef(hc, itemRef).flags&flagCollapsed == 0 {
			t.Fatal("expected .Hover item to be collapsed after Resize(110, 80, 1)")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental mismatch on pure-Resize collapsed .Hover child: %v", err)
		}
		got := resolveNodeByRef(hc, itemTextRef).cold.text.color
		if !approxFloat32(got.R, 0.9, 0.02) || !approxFloat32(got.B, 0.1, 0.02) {
			t.Fatalf("collapsed .Hover child text = %+v, want ancestor sampled Red ~(0.9, 0.1, 0.1)", got)
		}
	})

	t.Run("bg_transition_child_collapse_and_unfold_during_ancestor_delay_no_color_tear", func(t *testing.T) {
		t.Parallel()
		trigger := NewState(false)
		siblingTextRef := NewRef()
		itemRef := NewRef()
		itemTextRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			textC := red
			itemBg := testRGB(0.2, 0.2, 0.2)
			if trigger.Get(cx) {
				textC = blue
				itemBg = testRGB(0.2, 0.8, 0.2)
			}
			return Column(
				OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child:    Div(Text("visible-sib").Ref(siblingTextRef)).Style(NewStyle().Width(100).Height(30).Build()),
						},
						{
							Priority: 1,
							Child: Div(Text("bg-item").Ref(itemTextRef)).Ref(itemRef).Style(
								NewStyle().Width(80).Height(30).Background(itemBg).
									Transition(200 * time.Millisecond).Ease(Linear).Build(),
							),
						},
					},
				}).Style(NewStyle().Height(30).Build()),
			).Style(
				NewStyle().TextColor(textC).
					Delay(150 * time.Millisecond).
					Transition(200 * time.Millisecond).Ease(Linear).Build(),
			)
		}), true)
		hc.Resize(300, 80, 1)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start ancestor delayed TextColor (Red -> Blue) AND child Background transition.
		trigger.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(40 * time.Millisecond)
		assertVerifyClean(t, hc)

		// Collapse child during ancestor Delay, then unfold STILL during ancestor Delay.
		hc.Resize(110, 80, 1)
		assertVerifyClean(t, hc)
		if resolveNodeByRef(hc, itemRef).flags&flagCollapsed == 0 {
			t.Fatal("expected bg-transition item to be collapsed after Resize(110, 80, 1)")
		}
		hc.Advance(30 * time.Millisecond)
		assertVerifyClean(t, hc)
		hc.Resize(300, 80, 1)
		assertVerifyClean(t, hc)
		if resolveNodeByRef(hc, itemRef).flags&flagCollapsed != 0 {
			t.Fatal("expected bg-transition item to be unfolded after Resize(300, 80, 1)")
		}

		sibColor := resolveNodeByRef(hc, siblingTextRef).cold.text.color
		itemColor := resolveNodeByRef(hc, itemTextRef).cold.text.color
		if itemColor != sibColor || !approxFloat32(itemColor.R, 0.9, 0.02) || !approxFloat32(itemColor.B, 0.1, 0.02) {
			t.Fatalf("unfolded child text color = %+v, visible sibling = %+v, want both sampled Red ~(0.9, 0.1, 0.1)", itemColor, sibColor)
		}
	})
}

func TestUnwindPresentFailureRestoresScrollOffsetWhenPhase2DropsScrollable(t *testing.T) {
	t.Parallel()
	dropScroll := NewState(false)
	boxRef := NewRef()
	ctrl := NewScrollController()
	scrollEvents := 0

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		sb := NewStyle().Width(100).Height(60)
		if dropScroll.Get(cx) {
			sb.OverflowHidden()
		} else {
			sb.OverflowYScroll()
		}
		return Div(
			Div().Style(NewStyle().Width(100).Height(300).Build()),
		).Ref(boxRef).ScrollController(ctrl).OnScroll(func(*Cx, ScrollInfo) {
			scrollEvents++
		}).Style(sb.Build())
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	box := resolveNodeByRef(hc, boxRef)
	sc := box.scrollCold()
	if box.flags&flagScrollable == 0 || sc == nil {
		t.Fatal("expected initial OverflowYScroll node to be scrollable")
	}
	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
	})
	hc.Settle()
	assertVerifyClean(t, hc)
	if sc.offset.Y != 120 {
		t.Fatalf("pre-panic offset.Y = %v, want 120", sc.offset.Y)
	}
	eventsBefore := scrollEvents

	// Drop OverflowYScroll in Phase 1/2 -> Phase 2 syncNodeScrollableStyle clears scroll runtime ->
	// inject pre-PONR raw panic at step 2 -> unwindPresentFailure must restore flagScrollable and offset.Y == 120.
	pipe := hc.pipeline()
	dropScroll.Set(true)
	pipe.beforePublishStepHook = func(s int) {
		if s == 2 {
			panic("pre-PONR panic after Phase 2 dropped scrollable")
		}
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hc.Frame()
	}()
	pipe.beforePublishStepHook = nil
	if !panicked {
		t.Fatal("expected pre-PONR panic")
	}

	if box.flags&flagScrollable == 0 || sc.offset.Y != 120 || !sc.canScrollY {
		t.Fatalf("unwind failed to restore scrollable runtime: scrollable=%v canY=%v offset=%+v",
			box.flags&flagScrollable != 0, sc.canScrollY, sc.offset)
	}
	if sc.inDirtyPrev {
		t.Fatal("unwind must remove frame-added dirtyScrollPrev flag so next frame emits no spurious OnScroll")
	}

	// Revert dropScroll back to true->false before recovery frame: offset stays 120, zero spurious OnScroll, Oracle clean.
	dropScroll.Set(false)
	hc.Frame()
	assertVerifyClean(t, hc)
	if sc.offset.Y != 120 {
		t.Fatalf("post-recovery offset.Y = %v, want 120", sc.offset.Y)
	}
	if scrollEvents != eventsBefore {
		t.Fatalf("spurious OnScroll fired after rollback recovery: %d -> %d", eventsBefore, scrollEvents)
	}

	t.Run("non_scrollable_multipass_pass1_scrollable_pass2_non_scrollable_rollback", func(t *testing.T) {
		t.Parallel()
		boxRef2 := NewRef()
		hc2 := newAnimManualHeadless(t, Func(func(*Cx) Element {
			return Div(
				Div().Style(NewStyle().Width(100).Height(300).Build()),
			).Ref(boxRef2).Style(NewStyle().Width(100).Height(60).OverflowHidden().Build())
		}), true)
		hc2.Settle()
		assertVerifyClean(t, hc2)

		box2 := resolveNodeByRef(hc2, boxRef2)
		if box2.flags&flagScrollable != 0 || box2.scrollCold() != nil {
			t.Fatalf("expected pre-frame non-scrollable node with nil scrollCold, got flags=%v sc=%+v", box2.flags, box2.scrollCold())
		}
		pipe2 := hc2.pipeline()
		scrollStyle := NewStyle().Width(100).Height(60).OverflowYScroll().Build()
		hiddenStyle := NewStyle().Width(100).Height(60).OverflowHidden().Build()

		// Sub-case 1: non-scrollable -> scrollable (pass 1) -> non-scrollable (pass 2) -> rollback.
		pipe2.beginStyleAnimTx()
		pipe2.syncNodeScrollableStyle(box2, &scrollStyle.spec.core)
		if box2.flags&flagScrollable == 0 || box2.scrollCold() == nil || !box2.scrollCold().canScrollY {
			t.Fatal("expected pass 1 to mark node scrollable")
		}
		pipe2.syncNodeScrollableStyle(box2, &hiddenStyle.spec.core)
		if !box2.scrollCold().inDirtyPrev {
			t.Fatal("expected pass 2 drop to mark dirtyScrollPrev")
		}
		pipe2.rollbackStyleAnimTx(nil)
		if box2.flags&flagScrollable != 0 {
			t.Fatal("rollback must restore pre-frame non-scrollable flagScrollable == 0")
		}
		if sc2 := box2.scrollCold(); sc2 != nil && (sc2.canScrollY || sc2.canScrollX || sc2.inDirtyPrev) {
			t.Fatalf("rollback must clear pass-1/2 scroll runtime state, got canX=%v canY=%v inDirtyPrev=%v",
				sc2.canScrollX, sc2.canScrollY, sc2.inDirtyPrev)
		}

		// Sub-case 2: non-scrollable (sc != nil, clean) -> scrollable (pass 1) -> rollback (inDirtyPrev == false).
		pipe2.beginStyleAnimTx()
		pipe2.syncNodeScrollableStyle(box2, &scrollStyle.spec.core)
		pipe2.rollbackStyleAnimTx(nil)
		if box2.flags&flagScrollable != 0 || box2.scrollCold().canScrollY {
			t.Fatalf("single-pass enable rollback failed: scrollable=%v canY=%v",
				box2.flags&flagScrollable != 0, box2.scrollCold().canScrollY)
		}
	})
}

func TestSkipPaintCleanDynamicNodesDiscreteInputOracleClean(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)
	green := testRGB(0.1, 0.8, 0.2)
	cleanHoverRef := NewRef()
	cleanTransRef := NewRef()
	btnRef := NewRef()

	hc := newAnimManualHeadless(t, Column(
		Div().Ref(btnRef).Style(
			NewStyle().Width(60).Height(30).Background(blue).Active(NewStyle().Background(red).Build()).Build(),
		),
		Div().Ref(cleanHoverRef).Style(
			NewStyle().Width(60).Height(30).Background(green).Hover(NewStyle().Background(red).Build()).Build(),
		),
		Div().Ref(cleanTransRef).Style(
			NewStyle().Width(60).Height(30).Background(blue).Transition(150*time.Millisecond).Ease(Linear).Build(),
		),
	), true, withVerifyIncremental(true))
	hc.Settle()
	assertVerifyClean(t, hc)

	pipe := hc.pipeline()
	pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
	c0 := hc.Counters()
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(PointerButtonPrimary),
		PointerID: int(MousePointerID),
		PositionX: 10,
		PositionY: 10,
	})
	c1 := hc.Counters()
	if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
		t.Fatalf("expected skipPaint flush: %+v -> %+v", c0, c1)
	}
	if err := hc.pipeline().lastVerifyErr; err != nil {
		t.Fatalf("skipPaint incremental verification failed: %v", err)
	}
	cleanHover := resolveNodeByRef(hc, cleanHoverRef)
	cleanTrans := resolveNodeByRef(hc, cleanTransRef)
	if _, exists := hc.liveTree().presented.prevMap[cleanHover.id]; exists {
		t.Fatal("clean Hover node must not be promoted into prevMap on skipPaint")
	}
	if _, exists := hc.liveTree().presented.prevMap[cleanTrans.id]; exists {
		t.Fatal("clean Transition node must not be promoted into prevMap on skipPaint")
	}
	hc.Frame()
	assertVerifyClean(t, hc)

	t.Run("paint_bindings_style_closure_unchanged_and_changed_on_skip_paint", func(t *testing.T) {
		t.Parallel()
		bg := NewState(blue)
		plainPaintRef := NewRef()
		transPaintRef := NewRef()
		hitBtnRef := NewRef()

		hcPB := newAnimManualHeadless(t, Column(
			Div().Ref(hitBtnRef).Style(
				NewStyle().Width(60).Height(30).Background(blue).Active(NewStyle().Background(red).Build()).Build(),
			),
			Div().Ref(plainPaintRef).Style(
				NewStyle().Width(60).Height(30).Build(),
			).Paint(PaintBindings{
				Style: func(fc FrameClock, ps *PaintStyleBuilder) {
					ps.Background(bg.Get(fc))
				},
			}),
			Div().Ref(transPaintRef).Style(
				NewStyle().Width(60).Height(30).Transition(160*time.Millisecond).Ease(Linear).Build(),
			).Paint(PaintBindings{
				Style: func(fc FrameClock, ps *PaintStyleBuilder) {
					ps.Background(bg.Get(fc))
				},
			}),
		), true, withVerifyIncremental(true))
		hcPB.Settle()
		assertInFrameVerifyClean(t, hcPB)

		// 1. Unchanged PaintBindings.Style under skipPaint (main skips Phase 1, ref runs full Phase 1):
		// must leave prevMap clean and dirtyStyle == 0 on both nodes and both trees.
		pbPipe := hcPB.pipeline()
		pbPipe.tree.markDirty(pbPipe.tree.rootNode(), dirtyLayout)
		hcPB.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		assertInFrameVerifyClean(t, hcPB)
		plainHost := resolveNodeByRef(hcPB, plainPaintRef)
		transHost := resolveNodeByRef(hcPB, transPaintRef)
		for name, n := range map[string]*RenderNode{"plain": plainHost, "trans": transHost} {
			if _, exists := hcPB.liveTree().presented.prevMap[n.id]; exists {
				t.Fatalf("unchanged %s PaintBindings.Style node must not enter prevMap on skipPaint", name)
			}
			if n.dirty&dirtyStyle != 0 {
				t.Fatalf("unchanged %s PaintBindings.Style left dirtyStyle=0x%x", name, n.dirty)
			}
		}

		// 2. Real PaintBindings.Style change across two consecutive skipPaint frames:
		// - plain node promotes presented baseline (blue) into prevMap (first-write-wins);
		// - transitioning node holds t=0 baseline (blue) in dyn.resolved and arms dirtyStyle via animEntries.
		bg.Set(red)
		pbPipe.tree.markDirty(pbPipe.tree.rootNode(), dirtyLayout)
		cSkip1Before := hcPB.Counters()
		hcPB.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		if cAfter := hcPB.Counters(); cAfter.Layouts != cSkip1Before.Layouts+1 || cAfter.Paints != cSkip1Before.Paints {
			t.Fatalf("expected first changed skipPaint flush: %+v -> %+v", cSkip1Before, cAfter)
		}
		assertInFrameVerifyClean(t, hcPB)
		prev1, ok := hcPB.liveTree().presented.prevMap[plainHost.id]
		if !ok || !prev1.hasStyle || !approxColor(prev1.rs.bg, blue.Resolve(LightTheme())) {
			t.Fatalf("first skipPaint plain prevMap = (%+v, %v), want blue baseline", prev1, ok)
		}
		if plainHost.dirty&dirtyStyle == 0 || transHost.dirty&dirtyStyle == 0 {
			t.Fatalf("changed PaintBindings.Style must retain dirtyStyle across skipPaint: plain=0x%x trans=0x%x",
				plainHost.dirty, transHost.dirty)
		}

		bg.Set(green)
		pbPipe.tree.markDirty(pbPipe.tree.rootNode(), dirtyLayout)
		cSkip2Before := hcPB.Counters()
		hcPB.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		if cAfter := hcPB.Counters(); cAfter.Layouts != cSkip2Before.Layouts+1 || cAfter.Paints != cSkip2Before.Paints {
			t.Fatalf("expected second changed skipPaint flush: %+v -> %+v", cSkip2Before, cAfter)
		}
		assertInFrameVerifyClean(t, hcPB)
		prev2, ok := hcPB.liveTree().presented.prevMap[plainHost.id]
		if !ok || !prev2.hasStyle || !approxColor(prev2.rs.bg, blue.Resolve(LightTheme())) {
			t.Fatalf("second skipPaint must preserve first-write-wins blue baseline, got (%+v, %v)", prev2, ok)
		}

		// Visible frame clears prevMap, resolves plainHost to green, and starts blue->green transition on transHost.
		hcPB.Frame()
		assertInFrameVerifyClean(t, hcPB)
		if _, exists := hcPB.liveTree().presented.prevMap[plainHost.id]; exists {
			t.Fatal("visible frame did not clear prevMap after consuming changes")
		}
		if !approxColor(plainHost.cold.dynStyle.resolved.bg, green.Resolve(LightTheme())) {
			t.Fatalf("plain host visible frame bg = %+v, want green", plainHost.cold.dynStyle.resolved.bg)
		}
		if transHost.cold == nil || transHost.cold.anim == nil || transHost.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected active background transition from blue to green, got anim=%+v", transHost.cold.anim)
		}
		hcPB.Advance(80 * time.Millisecond)
		assertInFrameVerifyClean(t, hcPB)
		gotMid := transHost.cold.dynStyle.resolved.bg
		if approxColor(gotMid, blue.Resolve(LightTheme())) || approxColor(gotMid, green.Resolve(LightTheme())) {
			t.Fatalf("expected mid-transition color between blue and green, got %+v", gotMid)
		}
	})

	t.Run("bare_div_first_paint_bindings_preserves_static_prev_baseline", func(t *testing.T) {
		t.Parallel()
		attachPaint := NewState(false)
		bg := NewState(red)
		bareRef := NewRef()
		hitBtnRef := NewRef()

		hcBare := newAnimManualHeadless(t, Column(
			Div().Ref(hitBtnRef).Style(
				NewStyle().Width(60).Height(30).Background(blue).Active(NewStyle().Background(red).Build()).Build(),
			),
			Func(func(cx *Cx) Element {
				if !attachPaint.Get(cx) {
					return Div().Ref(bareRef)
				}
				return Div().Ref(bareRef).Paint(PaintBindings{
					Background: bg,
				})
			}),
		), true, withVerifyIncremental(true))
		hcBare.Settle()
		assertInFrameVerifyClean(t, hcBare)
		bareNode := resolveNodeByRef(hcBare, bareRef)
		if bareNode.hasResolvedDynStyle() {
			t.Fatal("bare Div() precondition violated: expected !hasResolvedDynStyle()")
		}

		// Attaching PaintBindings for the first time on a bare static Div() hits
		// paintNeedsPrev == true (paintChanged && !hasResolvedDynStyle) and records
		// the static baseline before replacing node style state.
		attachPaint.Set(true)
		hcBare.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		assertInFrameVerifyClean(t, hcBare)
		prev, ok := hcBare.liveTree().presented.prevMap[bareNode.id]
		if !ok || prev.hasStyle {
			t.Fatalf("bare Div first PaintBindings prevMap = (%+v, %v), want recorded empty static baseline (hasStyle=false)", prev, ok)
		}
		hcBare.Frame()
		assertInFrameVerifyClean(t, hcBare)
		if bareNode.cold == nil || bareNode.cold.dynStyle == nil || !approxColor(bareNode.cold.dynStyle.resolved.bg, red.Resolve(LightTheme())) {
			t.Fatalf("bare Div after visible frame resolved background != red: %+v", bareNode.cold)
		}
	})
}

func TestStyleTransitionMotionEpochRoundTripNoResurrect(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)
	green := testRGB(0.1, 0.8, 0.2)

	t.Run("without_movement_to_full_unchanged_and_changed", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sb := NewStyle().Width(60).Height(30).Transition(200 * time.Millisecond).Ease(Linear)
			switch phase.Get(cx) {
			case 0:
				sb.Background(blue).ScaleEffect(1.0)
			case 1:
				sb.Background(red).ScaleEffect(2.0)
			default:
				sb.Background(red).ScaleEffect(3.0)
			}
			return Div().Ref(boxRef).Style(sb.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		phase.Set(1)
		hc.Frame()
		hc.Advance(80 * time.Millisecond)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)
		if box.cold == nil || box.cold.anim == nil || box.cold.anim.channels[animChScale].phase == animSettled || box.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected active scale and bg transitions before epoch jump: %+v", box.cold.anim)
		}

		hc.app.setMotionMode(platform.MotionWithoutMovement)
		hc.app.setMotionMode(platform.MotionFull)
		hc.Frame()
		assertVerifyClean(t, hc)
		if box.cold.anim != nil && box.cold.anim.channels[animChScale].phase != animSettled {
			t.Fatal("scale channel must snap without resurrecting after WithoutMovement -> Full with unchanged target")
		}
		gotScale, _, _ := nodeVisualEffect(box)
		if !approxFloat32(gotScale, 2.0, 0.01) {
			t.Fatalf("snapped scale = %v, want 2.0", gotScale)
		}
		if box.cold.anim == nil || box.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatal("bg channel must keep animating across WithoutMovement -> Full")
		}

		hc.Advance(200 * time.Millisecond)
		assertVerifyClean(t, hc)
		phase.Set(0)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		hc.app.setMotionMode(platform.MotionWithoutMovement)
		hc.app.setMotionMode(platform.MotionFull)
		phase.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		midScale, _, _ := nodeVisualEffect(box)
		if !approxFloat32(midScale, 2.0, 0.06) {
			t.Fatalf("changed target after epoch jump must start from snappedFrom=1.0 to 3.0 (mid 2.0), got %v", midScale)
		}
	})

	t.Run("instant_to_full_unchanged_and_changed", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sb := NewStyle().Width(60).Height(30).Transition(200 * time.Millisecond).Ease(Linear)
			switch phase.Get(cx) {
			case 0:
				sb.Background(blue).ScaleEffect(1.0)
			case 1:
				sb.Background(red).ScaleEffect(2.0)
			default:
				sb.Background(green).ScaleEffect(3.0)
			}
			return Div().Ref(boxRef).Style(sb.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		phase.Set(1)
		hc.Frame()
		hc.Advance(80 * time.Millisecond)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)

		hc.app.setMotionMode(platform.MotionInstant)
		hc.app.setMotionMode(platform.MotionFull)
		hc.Frame()
		assertVerifyClean(t, hc)
		if box.cold.anim != nil && (box.cold.anim.channels[animChBg].phase != animSettled || box.cold.anim.channels[animChScale].phase != animSettled) {
			t.Fatalf("channels must snap without resurrecting after Instant -> Full: %+v", box.cold.anim)
		}
		if !approxFloat32(box.cold.dynStyle.resolved.bg.R, 0.9, 0.02) {
			t.Fatalf("snapped bg = %+v, want Red", box.cold.dynStyle.resolved.bg)
		}

		phase.Set(0)
		hc.Frame()
		hc.Advance(80 * time.Millisecond)
		assertVerifyClean(t, hc)

		hc.app.setMotionMode(platform.MotionInstant)
		hc.app.setMotionMode(platform.MotionFull)
		phase.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		midBg := box.cold.dynStyle.resolved.bg
		if !approxFloat32(midBg.G, 0.5, 0.06) || !approxFloat32(midBg.B, 0.55, 0.06) {
			t.Fatalf("bg after Instant -> Full + new target must start from snappedFrom=Blue to Green, got %+v", midBg)
		}
	})
}

func TestPrePONRRollbackPreservesFlagHiddenInvariantOnOverflowRow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		startWidth float32
		nextWidth  float32
	}{
		{name: "collapse_then_panic", startWidth: 320, nextWidth: 110},
		{name: "unfold_then_panic", startWidth: 110, nextWidth: 320},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toggle := NewState(false)
			itemRef := NewRef()
			red := testRGB(0.9, 0.1, 0.1)
			blue := testRGB(0.1, 0.2, 0.9)

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				bg := blue
				if toggle.Get(cx) {
					bg = red
				}
				return OverflowRow(OverflowRowSpec{
					Items: []OverflowItemSpec{
						{
							Priority: 10,
							Child:    Div().Style(NewStyle().Width(90).Height(30).Build()),
						},
						{
							Priority: 1,
							Child: Div().Ref(itemRef).Style(
								NewStyle().Width(90).Height(30).Background(bg).
									Hover(NewStyle().Background(red).Build()).Build(),
							),
						},
					},
				}).Style(NewStyle().Height(30).Build())
			}), true)
			hc.Resize(tc.startWidth, 100, 1)
			hc.Settle()
			assertVerifyClean(t, hc)

			item := resolveNodeByRef(hc, itemRef)
			pipe := hc.pipeline()
			toggle.Set(true)
			pipe.viewWidth = tc.nextWidth
			pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
			pipe.beforePublishStepHook = func(step int) {
				if step == 2 {
					panic("pre-PONR OverflowRow rollback test")
				}
			}
			panicked := false
			func() {
				defer func() {
					if recover() != nil {
						panicked = true
					}
				}()
				hc.Frame()
			}()
			pipe.beforePublishStepHook = nil
			if !panicked {
				t.Fatal("expected pre-PONR panic")
			}
			gotHidden := item.flags&flagHidden != 0
			wantHidden := item.flags&(flagStyleHidden|flagCollapsed) != 0
			if gotHidden != wantHidden {
				t.Fatalf("flagHidden invariant violated after unwind: flags=0x%x hidden=%v want=%v", item.flags, gotHidden, wantHidden)
			}

			pipe.beginStyleAnimTx()
			entry := pipe.styleTx.ensureDynEntry(item)
			origFlags := item.flags
			updateFlag(&item.flags, flagCollapsed, origFlags&flagCollapsed == 0)
			_, _, _, _, _, _, _, prevFlags, _, _ := pipe.resolveDynamicPrevBaseline(item, item.cold.dynStyle, entry)
			item.flags = origFlags
			pipe.clearStyleAnimTx()
			if (prevFlags&flagHidden != 0) != (prevFlags&(flagStyleHidden|flagCollapsed) != 0) {
				t.Fatalf("resolveDynamicPrevBaseline prevFlags invariant violated: 0x%x", prevFlags)
			}

			hc.Frame()
			assertVerifyClean(t, hc)
		})
	}
}

func TestCrossWithThemeMigrationAfterSkipPaintRollbackAndOverlay(t *testing.T) {
	t.Parallel()
	themeA := *LightTheme()
	themeA.Accent = testRGB(0.1, 0.2, 0.9)
	themeB := *DarkTheme()
	themeB.Accent = testRGB(0.9, 0.2, 0.1)

	for _, viaRollback := range []bool{false, true} {
		name := "container_skipPaint_then_descendant_transition"
		if viaRollback {
			name = "container_rollback_then_descendant_transition"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gk := NewGlobalKey()
			inB := NewState(false)
			descTick := NewState(0)
			descRef := NewRef()
			red := testRGB(0.9, 0.1, 0.1)

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				container := Div(
					Func(func(innerCx *Cx) Element {
						pad := float32(descTick.Get(innerCx))
						return Div().Ref(descRef).Style(
							NewStyle().Width(60).Height(30).Padding(pad).Background(ColorAccent).
								Transition(200 * time.Millisecond).Ease(Linear).Build(),
						)
					}),
				).GlobalKey(gk).Style(NewStyle().Width(80).Height(40).Build())
				btn := Div().Style(NewStyle().Width(40).Height(20).Active(NewStyle().Background(red).Build()).Build())
				if inB.Get(cx) {
					return Column(btn, WithTheme(&themeA, Div()), WithTheme(&themeB, Div(container)))
				}
				return Column(btn, WithTheme(&themeA, Div(container)), WithTheme(&themeB, Div()))
			}), true, withVerifyIncremental(true))
			hc.Settle()
			assertVerifyClean(t, hc)

			inB.Set(true)
			pipe := hc.pipeline()
			if viaRollback {
				pipe.beforePublishStepHook = func(step int) {
					if step == 2 {
						panic("pre-PONR rollback after migration")
					}
				}
				panicked := false
				func() {
					defer func() {
						if recover() != nil {
							panicked = true
						}
					}()
					hc.Frame()
				}()
				pipe.beforePublishStepHook = nil
				if !panicked {
					t.Fatal("expected pre-PONR panic")
				}
			} else {
				hc.SendPointer(corebridge.PointerInput{
					Phase:     corebridge.PointerPhaseDown,
					Type:      corebridge.PointerTypeMouse,
					Primary:   true,
					Button:    uint8(PointerButtonPrimary),
					PointerID: int(MousePointerID),
					PositionX: 10,
					PositionY: 10,
				})
				if err := hc.pipeline().lastVerifyErr; err != nil {
					t.Fatalf("skipPaint incremental verification failed: %v", err)
				}
			}

			descTick.Set(1)
			hc.Frame()
			assertVerifyClean(t, hc)
			hc.Advance(100 * time.Millisecond)
			assertVerifyClean(t, hc)

			desc := resolveNodeByRef(hc, descRef)
			if desc.cold == nil || desc.cold.anim == nil || desc.cold.anim.channels[animChBg].phase == animSettled {
				t.Fatalf("expected active bg transition on descendant after deferred cross-theme migration, got anim=%+v", desc.cold.anim)
			}
			got := desc.cold.dynStyle.resolved.bg
			if !approxFloat32(got.R, 0.5, 0.06) || !approxFloat32(got.B, 0.5, 0.06) {
				t.Fatalf("descendant bg midpoint = %+v, want ~(0.5, 0.2, 0.5)", got)
			}
		})
	}

	t.Run("globalkey_overlay_cross_theme_migration_and_reactivation", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		anchorRef := NewRef()
		directRef := NewRef()
		memoRef := NewRef()
		inB := NewState(false)
		hideAnchor := NewState(false)
		memoTick := NewState(0)

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			anchorStyle := NewStyle().Width(60).Height(20)
			if hideAnchor.Get(cx) {
				anchorStyle.Hidden(true)
			}
			anchor := Div().Ref(anchorRef).Style(anchorStyle.Build())
			ov := GlobalKeyed(gk, Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Content: func(*Cx) Element {
					return Column(
						Div().Ref(directRef).Style(
							NewStyle().Width(60).Height(20).Background(ColorAccent).
								Transition(200*time.Millisecond).Ease(Linear).Build(),
						),
						Func(func(innerCx *Cx) Element {
							_ = memoTick.Get(innerCx)
							return Div().Ref(memoRef).Style(
								NewStyle().Width(60).Height(20).Background(ColorAccent).
									Transition(200 * time.Millisecond).Ease(Linear).Build(),
							)
						}),
					)
				},
			}))
			if inB.Get(cx) {
				return Column(anchor, WithTheme(&themeA, Div()), WithTheme(&themeB, Div(ov)))
			}
			return Column(anchor, WithTheme(&themeA, Div(ov)), WithTheme(&themeB, Div()))
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		inB.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)

		direct := resolveNodeByRef(hc, directRef)
		memo := resolveNodeByRef(hc, memoRef)
		if direct.cold == nil || direct.cold.anim == nil || direct.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected active bg transition on rebuilt overlay child, got anim=%+v", direct.cold.anim)
		}
		if memo.cold == nil || memo.cold.anim == nil || memo.cold.anim.channels[animChBg].phase == animSettled {
			t.Fatalf("expected active bg transition on memoized overlay descendant, got anim=%+v", memo.cold.anim)
		}
		gotDirect := direct.cold.dynStyle.resolved.bg
		gotMemo := memo.cold.dynStyle.resolved.bg
		if !approxFloat32(gotDirect.R, 0.5, 0.06) || !approxFloat32(gotDirect.B, 0.5, 0.06) {
			t.Fatalf("overlay direct child bg midpoint = %+v, want ~(0.5, 0.2, 0.5)", gotDirect)
		}
		if !approxFloat32(gotMemo.R, 0.5, 0.06) || !approxFloat32(gotMemo.B, 0.5, 0.06) {
			t.Fatalf("overlay memoized child bg midpoint = %+v, want ~(0.5, 0.2, 0.5)", gotMemo)
		}

		hc.Advance(120 * time.Millisecond)
		assertVerifyClean(t, hc)
		ovID := hc.liveTree().overlays[0]
		ovNode := hc.liveTree().arena.resolve(ovID)

		hideAnchor.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		if ovNode.overlayCold().presentedTheme != nil {
			t.Fatal("deactivating overlay must clear overlayCold.presentedTheme")
		}

		hideAnchor.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)
		if ovNode.overlayCold().presentedTheme == nil || *ovNode.overlayCold().presentedTheme != themeB {
			t.Fatalf("re-activating overlay must sync presentedTheme to themeB, got %+v", ovNode.overlayCold().presentedTheme)
		}
	})
}

func TestSkipPaintDueDelayWakeMatchesOracle(t *testing.T) {
	t.Parallel()
	start := NewState(false)
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		bg := blue
		if start.Get(cx) {
			bg = red
		}
		return Column(
			Div().Style(NewStyle().Width(60).Height(30).Active(NewStyle().Background(red).Build()).Build()),
			Div().Style(
				NewStyle().Width(60).Height(30).Background(bg).
					Delay(50*time.Millisecond).Transition(200*time.Millisecond).Ease(Linear).Build(),
			),
		)
	}), true, withVerifyIncremental(true))
	hc.Settle()
	assertVerifyClean(t, hc)

	start.Set(true)
	hc.Frame()
	assertVerifyClean(t, hc)

	pipe := hc.pipeline()
	pipe.now = pipe.now.Add(60 * time.Millisecond)
	pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
	c0 := hc.Counters()
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(PointerButtonPrimary),
		PointerID: int(MousePointerID),
		PositionX: 10,
		PositionY: 10,
	})
	c1 := hc.Counters()
	if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
		t.Fatalf("expected skipPaint flush: %+v -> %+v", c0, c1)
	}
	if err := hc.pipeline().lastVerifyErr; err != nil {
		t.Fatalf("skipPaint incremental verification failed: %v", err)
	}
	hc.Frame()
	assertVerifyClean(t, hc)
}

func TestSkipPaintExactDelayStartDoesNotFreezeTransition(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)

	for _, tc := range []struct {
		name       string
		ease       Easing
		dur        time.Duration
		withOp     bool
		settleWait time.Duration
	}{
		{name: "linear_background", ease: Linear, dur: 200 * time.Millisecond, withOp: false, settleWait: 260 * time.Millisecond},
		{name: "spring_background_and_opacity", ease: Spring, dur: 100 * time.Millisecond, withOp: true, settleWait: 260 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start := NewState(false)
			boxRef := NewRef()

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				bg := blue
				op := float32(0.25)
				if start.Get(cx) {
					bg = red
					op = 1.0
				}
				sb := NewStyle().Width(60).Height(30).Background(bg).
					Delay(50 * time.Millisecond).Transition(tc.dur).Ease(tc.ease)
				if tc.withOp {
					sb.Opacity(op)
				}
				return Column(
					Div().Style(NewStyle().Width(60).Height(30).Active(NewStyle().Background(red).Build()).Build()),
					Div().Ref(boxRef).Style(sb.Build()),
				)
			}), true, withVerifyIncremental(true))
			hc.Settle()
			assertVerifyClean(t, hc)

			start.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)

			pipe := hc.pipeline()
			t0 := pipe.now
			pipe.now = t0.Add(50 * time.Millisecond)
			pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
			c0 := hc.Counters()
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseDown,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				Button:    uint8(PointerButtonPrimary),
				PointerID: int(MousePointerID),
				PositionX: 10,
				PositionY: 10,
			})
			c1 := hc.Counters()
			if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
				t.Fatalf("%s: expected skipPaint flush at now==ch.start: %+v -> %+v", tc.name, c0, c1)
			}
			if err := pipe.lastVerifyErr; err != nil {
				t.Fatalf("%s: skipPaint incremental verification failed: %v", tc.name, err)
			}

			// Advance to t0+150ms (mid-flight) and verify transition progresses rather than freezing.
			pipe.now = t0.Add(150 * time.Millisecond)
			hc.Frame()
			assertVerifyClean(t, hc)
			box := resolveNodeByRef(hc, boxRef)
			rs, _ := box.effectiveResolvedStyle()
			blueR := blue.Resolve(LightTheme()).R
			redR := red.Resolve(LightTheme()).R
			maxR := redR - 0.1
			if tc.ease == Spring {
				maxR = redR + 0.2
			}
			if rs == nil || !(rs.bg.R > blueR+0.1 && rs.bg.R < maxR) {
				t.Fatalf("%s: expected mid-flight bg at t0+150ms, got %+v", tc.name, rs)
			}
			if tc.withOp && !(box.opacity > 0.35) {
				t.Fatalf("%s: expected mid-flight opacity > 0.35 at t0+150ms, got %v", tc.name, box.opacity)
			}
			if box.cold == nil || box.cold.anim == nil || !hc.liveTree().anim.hasTransition(box.id) {
				t.Fatalf("%s: expected active transition at t0+150ms", tc.name)
			}

			// Advance to t0+260ms and verify transition completes and clears n.cold.anim.
			pipe.now = t0.Add(tc.settleWait)
			hc.Frame()
			assertVerifyClean(t, hc)
			if box.cold != nil && box.cold.anim != nil {
				t.Fatalf("%s: expected n.cold.anim cleared at t0+%v, got %+v", tc.name, tc.settleWait, box.cold.anim)
			}
			rs, _ = box.effectiveResolvedStyle()
			if rs == nil || rs.bg != red.Resolve(LightTheme()) {
				t.Fatalf("%s: expected settled red bg, got %+v", tc.name, rs)
			}
			if tc.withOp && !approxFloat32(box.opacity, 1.0, 1e-4) {
				t.Fatalf("%s: expected settled opacity=1, got %v", tc.name, box.opacity)
			}
		})
	}
}

func TestUnwindPresentFailureScrollAxisSwitchWithSameFrameScrollBy(t *testing.T) {
	t.Parallel()
	useX := NewState(false)
	boxRef := NewRef()
	ctrl := NewScrollController()
	normalRef := NewRef()
	normalCtrl := NewScrollController()

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		sb := NewStyle().Width(100).Height(60)
		if useX.Get(cx) {
			sb.OverflowXScroll()
		} else {
			sb.OverflowYScroll()
		}
		return Column(
			Div(
				Div().Style(NewStyle().Width(300).Height(300).Build()),
			).Ref(boxRef).ScrollController(ctrl).Style(sb.Build()),
			Div(
				Div().Style(NewStyle().Width(100).Height(300).Build()),
			).Ref(normalRef).ScrollController(normalCtrl).Style(NewStyle().Width(100).Height(60).OverflowYScroll().Build()),
		)
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
		normalCtrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 80, ScrollOptions{})
	})
	hc.Settle()
	assertVerifyClean(t, hc)
	box := resolveNodeByRef(hc, boxRef)
	sc := box.scrollCold()
	normalBox := resolveNodeByRef(hc, normalRef)
	normalSc := normalBox.scrollCold()
	if sc.offset != (Point{X: 0, Y: 120}) || normalSc.offset != (Point{X: 0, Y: 80}) {
		t.Fatalf("pre-panic offsets = (%+v, %+v), want ((0,120), (0,80))", sc.offset, normalSc.offset)
	}

	pipe := hc.pipeline()
	pipe.beforePublishStepHook = func(step int) {
		if step == 2 {
			panic("pre-PONR panic after axis switch + ScrollBy")
		}
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hc.Run(func(any) {
			useX.Set(true)
			ctrl.ScrollBy(hc.win.pipeline.tree.baseCx(), Point{X: 50, Y: 0}, ScrollOptions{})
			normalCtrl.ScrollBy(hc.win.pipeline.tree.baseCx(), Point{X: 0, Y: 40}, ScrollOptions{})
		})
	}()
	pipe.beforePublishStepHook = nil
	if !panicked {
		t.Fatal("expected pre-PONR panic")
	}
	if sc.offset != (Point{X: 0, Y: 120}) || !sc.canScrollY || sc.canScrollX {
		t.Fatalf("post-unwind scroll state = (offset=%+v canX=%v canY=%v), want ((0,120), false, true)",
			sc.offset, sc.canScrollX, sc.canScrollY)
	}
	if normalSc.offset != (Point{X: 0, Y: 80}) {
		t.Fatalf("post-unwind normal scroll offset = %+v, want (0, 80)", normalSc.offset)
	}

	useX.Set(false)
	hc.Frame()
	assertVerifyClean(t, hc)
	if sc.offset != (Point{X: 0, Y: 120}) {
		t.Fatalf("post-recovery offset = %+v, want (0, 120)", sc.offset)
	}
	if normalSc.offset != (Point{X: 0, Y: 120}) {
		t.Fatalf("post-recovery replayed normal ScrollBy offset = %+v, want (0, 120)", normalSc.offset)
	}
}

func TestUnwindPresentFailureScrollSnapDirectRecoveryWithoutRevert(t *testing.T) {
	t.Parallel()

	t.Run("overflowY_to_overflowX_keep_useX_true", func(t *testing.T) {
		t.Parallel()
		useX := NewState(false)
		var refs [5]*Ref
		var ctrls [5]*ScrollController
		for i := range refs {
			refs[i] = NewRef()
			ctrls[i] = NewScrollController()
		}

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sb := NewStyle().Width(100).Height(60)
			if useX.Get(cx) {
				sb.OverflowXScroll()
			} else {
				sb.OverflowYScroll()
			}
			st := sb.Build()
			var items []Element
			for i := range refs {
				items = append(items, Div(
					Div().Style(NewStyle().Width(300).Height(300).Shrink(0).Build()),
				).Ref(refs[i]).ScrollController(ctrls[i]).Style(st))
			}
			return Column(items...)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.Run(func(any) {
			for _, c := range ctrls {
				c.ScrollToY(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
			}
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic on Y->X direct recovery")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			hc.Run(func(any) {
				useX.Set(true)
				ctrls[0].ScrollBy(hc.win.pipeline.tree.baseCx(), Point{X: 50, Y: 0}, ScrollOptions{})
			})
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		for i, r := range refs {
			sc := resolveNodeByRef(hc, r).scrollCold()
			if sc.offset != (Point{X: 0, Y: 120}) || !sc.canScrollY || sc.canScrollX {
				t.Fatalf("box[%d] post-unwind = (offset=%+v canX=%v canY=%v), want ((0,120), false, true)",
					i, sc.offset, sc.canScrollX, sc.canScrollY)
			}
		}

		// Recover directly with useX still true (no state revert).
		hc.Frame()
		assertVerifyClean(t, hc)
		for i, r := range refs {
			sc := resolveNodeByRef(hc, r).scrollCold()
			wantOff := Point{X: 0, Y: 0}
			if i == 0 {
				wantOff = Point{X: 50, Y: 0}
			}
			if !sc.canScrollX || sc.canScrollY || sc.viewport != (Size{Width: 100, Height: 60}) ||
				sc.max != (Point{X: 200, Y: 0}) || sc.offset != wantOff {
				t.Fatalf("box[%d] post-direct-recovery = (canX=%v canY=%v vp=%+v max=%+v off=%+v), want (true,false,(100,60),(200,0),%+v)",
					i, sc.canScrollX, sc.canScrollY, sc.viewport, sc.max, sc.offset, wantOff)
			}
		}
	})

	t.Run("overflowVisible_to_overflowY_direct_recovery", func(t *testing.T) {
		t.Parallel()
		scrollable := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sb := NewStyle().Width(100).Height(60)
			if scrollable.Get(cx) {
				sb.OverflowYScroll()
			}
			return Div(
				Div().Style(NewStyle().Width(100).Height(300).Build()),
			).Ref(boxRef).Style(sb.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic on Visible->Y direct recovery")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			scrollable.Set(true)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		box := resolveNodeByRef(hc, boxRef)
		if box.flags&flagScrollable != 0 {
			t.Fatal("post-unwind must restore non-scrollable flag")
		}

		// Recover directly with scrollable still true (no state revert).
		hc.Frame()
		assertVerifyClean(t, hc)
		sc := box.scrollCold()
		if box.flags&flagScrollable == 0 || sc == nil || !sc.canScrollY || sc.canScrollX ||
			sc.viewport != (Size{Width: 100, Height: 60}) || sc.max != (Point{X: 0, Y: 240}) || sc.offset != (Point{}) {
			t.Fatalf("post-direct-recovery scroll state = (flags=%v sc=%+v), want scrollable Y vp=(100,60) max=(0,240) off=(0,0)",
				box.flags&flagScrollable != 0, sc)
		}
	})
}

func TestSyncNodeStyleStaticToDynamicStateSlotPreservesPrevMapBaseline(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)

	for _, tc := range []struct {
		name     string
		disabled bool
		focused  bool
	}{
		{name: "focused_slot", focused: true},
		{name: "disabled_slot", disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			useDyn := NewState(false)
			boxRef := NewRef()

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				sb := NewStyle().Width(60).Height(30).Background(blue)
				if useDyn.Get(cx) {
					slot := NewStyle().Background(red).Build()
					if tc.focused {
						sb.Focus(slot)
					}
					if tc.disabled {
						sb.Disabled(slot)
					}
					sb.Transition(200 * time.Millisecond).Ease(Linear)
				}
				el := Div().Ref(boxRef).Style(sb.Build())
				if tc.focused {
					el = el.Focusable(true)
				}
				if tc.disabled {
					el = el.Disabled(true)
				}
				return el
			}), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			if tc.focused {
				hc.Run(func(any) {
					boxRef.Focus(hc.win.pipeline.tree.baseCx())
				})
				hc.Settle()
				assertVerifyClean(t, hc)
			}
			box := resolveNodeByRef(hc, boxRef)
			if tc.focused && box.flags&flagHasFocus == 0 {
				t.Fatal("precondition failed: expected static node focused")
			}
			if tc.disabled && box.flags&flagDisabled == 0 {
				t.Fatal("precondition failed: expected static node disabled")
			}

			// Switch static -> dynamic with identical core + state slot override + Transition(200ms).
			useDyn.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)
			if box.cold == nil || box.cold.anim == nil || !hc.liveTree().anim.hasTransition(box.id) {
				t.Fatalf("%s: first frame after static->dynamic switch must start animMoving", tc.name)
			}
			rs0, _ := box.effectiveResolvedStyle()
			if rs0 == nil || !approxFloat32(rs0.bg.R, blue.Resolve(LightTheme()).R, 1e-3) {
				t.Fatalf("%s: first frame must start from static blue baseline, not jump to red: got %+v", tc.name, rs0)
			}

			hc.Advance(100 * time.Millisecond)
			assertVerifyClean(t, hc)
			rsMid, _ := box.effectiveResolvedStyle()
			if rsMid == nil || !(rsMid.bg.R > 0.35 && rsMid.bg.R < 0.65) {
				t.Fatalf("%s: expected intermediate color at 100ms, got %+v", tc.name, rsMid)
			}

			hc.Advance(120 * time.Millisecond)
			assertVerifyClean(t, hc)
			if box.cold.anim != nil {
				t.Fatalf("%s: expected transition settled and cleared, got %+v", tc.name, box.cold.anim)
			}
			rsEnd, _ := box.effectiveResolvedStyle()
			if rsEnd == nil || rsEnd.bg != red.Resolve(LightTheme()) {
				t.Fatalf("%s: expected settled red bg, got %+v", tc.name, rsEnd)
			}
		})
	}
}

func TestScaleLayerModePhaseTransitionsMarkDirtyPaintWhenEffUnchanged(t *testing.T) {
	t.Parallel()

	t.Run("easeOut_tail_rounding_settle_demotes_layer_without_effChanged", func(t *testing.T) {
		t.Parallel()
		scaled := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sc := float32(1.5)
			if scaled.Get(cx) {
				sc = 2.0
			}
			return Div().Ref(boxRef).Style(
				NewStyle().Width(60).Height(40).Background(testRGB(0.2, 0.5, 0.8)).
					ScaleEffect(sc).Transition(100 * time.Millisecond).Ease(EaseOut).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		scaled.Set(true)
		hc.Frame()
		// Advance to 99.9ms: EaseOut cubic tail rounds float32 scale to exact target 2.0 while still animMoving.
		hc.Advance(99900 * time.Microsecond)
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		gotScale, _, _ := nodeVisualEffect(box)
		if gotScale != 2.0 {
			t.Fatalf("precondition failed: expected EaseOut tail rounded to exact 2.0, got %v", gotScale)
		}
		if !nodeHasLiveMovingScale(box) {
			t.Fatal("precondition failed: expected animMoving before settle")
		}
		sc := hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || sc.Layers[0].Scale != 2.0 {
			t.Fatalf("precondition failed: expected moving scale PushLayer(2.0), got %+v", sc.Layers)
		}

		// Settle frame: effScale remains 2.0 (effChanged==false), yet animMoving->animSettled must mark dirtyPaint & demote layer.
		paintsBefore := hc.Counters().Paints
		hc.Advance(1 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("EaseOut tail settle with effChanged==false must repaint: paints %d -> %d",
				paintsBefore, hc.Counters().Paints)
		}
		if nodeHasLiveMovingScale(box) || box.cold.anim != nil {
			t.Fatalf("expected settled anim cleared, got anim=%+v", box.cold.anim)
		}
		sc = hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 0 {
			t.Fatalf("settled static scale must demote back to SetTransform (0 layers), got %+v", sc.Layers)
		}
	})

	t.Run("delay_to_moving_promotes_layer_without_effChanged", func(t *testing.T) {
		t.Parallel()
		scaled := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sc := float32(1.5)
			if scaled.Get(cx) {
				sc = 2.0
			}
			return Div().Ref(boxRef).Style(
				NewStyle().Width(60).Height(40).Background(testRGB(0.2, 0.5, 0.8)).
					ScaleEffect(sc).Transition(100 * time.Millisecond).Delay(50 * time.Millisecond).Ease(Linear).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		scaled.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		if box.cold == nil || box.cold.anim == nil || box.cold.anim.channels[animChScale].phase != animDelayed {
			t.Fatalf("expected animDelayed during delay window, got %+v", box.cold.anim)
		}
		if nodeHasLiveMovingScale(box) {
			t.Fatal("delayed scale channel must not report nodeHasLiveMovingScale")
		}
		if sc := hc.pipeline().render.presentedScene(); len(sc.Layers) != 0 {
			t.Fatalf("delayed static scale must keep 0 layers, got %+v", sc.Layers)
		}

		// Advance exact 50ms delay: now == start, sampled value is still 1.5 (effChanged==false),
		// yet animDelayed->animMoving must mark dirtyPaint & promote to PushLayer(1.5).
		paintsBefore := hc.Counters().Paints
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("Delay->Moving frame with effChanged==false must repaint: paints %d -> %d",
				paintsBefore, hc.Counters().Paints)
		}
		if !nodeHasLiveMovingScale(box) {
			t.Fatal("expected nodeHasLiveMovingScale == true at Delay->Moving boundary")
		}
		sc := hc.pipeline().render.presentedScene()
		if len(sc.Layers) != 1 || sc.Layers[0].Scale != 1.5 {
			t.Fatalf("Delay->Moving frame must promote to PushLayer(1.5), got %+v", sc.Layers)
		}
	})

	t.Run("reduce_motion_toggle_demotes_layer_without_effChanged", func(t *testing.T) {
		t.Parallel()
		scaled := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			sc := float32(1.5)
			if scaled.Get(cx) {
				sc = 2.0
			}
			return Div().Ref(boxRef).Style(
				NewStyle().Width(60).Height(40).Background(testRGB(0.2, 0.5, 0.8)).
					ScaleEffect(sc).Transition(100 * time.Millisecond).Ease(EaseOut).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		scaled.Set(true)
		hc.Frame()
		hc.Advance(99900 * time.Microsecond)
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		gotScale, _, _ := nodeVisualEffect(box)
		if gotScale != 2.0 || !nodeHasLiveMovingScale(box) {
			t.Fatalf("precondition failed: scale=%v moving=%v", gotScale, nodeHasLiveMovingScale(box))
		}

		paintsBefore := hc.Counters().Paints
		hc.app.setMotionMode(platform.MotionWithoutMovement)
		hc.Frame()
		assertVerifyClean(t, hc)
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("ReduceMotion toggle with effChanged==false must repaint: paints %d -> %d",
				paintsBefore, hc.Counters().Paints)
		}
		if nodeHasLiveMovingScale(box) || box.cold.anim != nil {
			t.Fatalf("expected anim cleared under MotionWithoutMovement, got %+v", box.cold.anim)
		}
		if sc := hc.pipeline().render.presentedScene(); len(sc.Layers) != 0 {
			t.Fatalf("ReduceMotion toggle must demote back to SetTransform (0 layers), got %+v", sc.Layers)
		}
	})
}

func TestSkipPaintUnchangedNextAnimDelayChangeMarksDirtyStyle(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)
	blue := testRGB(0.1, 0.2, 0.9)

	t.Run("delay_boundary_and_desynced_delayAt_mark_dirtyStyle_on_skipPaint", func(t *testing.T) {
		t.Parallel()
		step := NewState(0)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			s := step.Get(cx)
			sb := NewStyle().Width(60).Height(30).Background(blue).Opacity(0.2).
				Transition(200 * time.Millisecond).Ease(Linear)
			switch s {
			case 1:
				sb.Opacity(1.0)
			case 2:
				sb.Opacity(1.0).Background(red).Delay(50 * time.Millisecond)
			}
			return Column(
				Div().Style(NewStyle().Width(60).Height(30).Active(NewStyle().Background(red).Build()).Build()),
				Div().Ref(boxRef).Style(sb.Build()),
			)
		}), true, withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start Opacity moving at t0.
		step.Set(1)
		hc.Frame()
		assertVerifyClean(t, hc)

		// At t0+20ms, add delayed Background (start = t0+70ms) while Opacity remains moving.
		hc.Advance(20 * time.Millisecond)
		step.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		pipe := hc.pipeline()
		delayStart := hc.liveTree().anim.delayWakes[box.id].transitionAt
		if delayStart.IsZero() || !hc.liveTree().anim.hasTransition(box.id) {
			t.Fatalf("expected moving opacity + armed delayAt, got delayStart=%v moving=%v",
				delayStart, hc.liveTree().anim.hasTransition(box.id))
		}
		if box.cold == nil || box.cold.anim == nil || box.cold.anim.channels[animChBg].phase != animDelayed {
			t.Fatalf("expected committed animChBg phase == animDelayed, got %+v", box.cold.anim)
		}

		// Sub-case A: while now < delayStart (*n.cold.anim == e.nextAnim and hasTransition == e.moving == true),
		// desyncing recorded transitionAt causes skipPaint deferStyleAnimTxForSkipPaint to detect
		// !rec.transitionAt.Equal(e.delayAt) and re-mark dirtyStyle.
		hc.liveTree().anim.setDelayWake(box.id, delaySlotTransition, time.Time{})
		pipe.now = delayStart.Add(-10 * time.Millisecond)
		pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
		pipe.tree.markDirty(box, dirtyStyle)
		pipe.verifyOnly = true
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		pipe.verifyOnly = false
		if box.dirty&dirtyStyle == 0 {
			t.Fatal("expected skipPaint to mark dirtyStyle when transitionAt differed with equal nextAnim")
		}
		hc.liveTree().anim.setDelayWake(box.id, delaySlotTransition, delayStart)
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseUp,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})

		// Sub-case B: trigger skipPaint flush at exact now == delayStart. Staged animChBg advances
		// from animDelayed to animMoving (and e.delayAt becomes zero), while skipPaint preserves the
		// committed animDelayed snapshot and marks dirtyStyle so the next painted frame commits it.
		pipe.now = delayStart
		pipe.tree.markDirty(pipe.tree.rootNode(), dirtyLayout)
		pipe.tree.markDirty(box, dirtyStyle)
		c0 := hc.Counters()
		hc.SendPointer(corebridge.PointerInput{
			Phase:     corebridge.PointerPhaseDown,
			Type:      corebridge.PointerTypeMouse,
			Primary:   true,
			Button:    uint8(PointerButtonPrimary),
			PointerID: int(MousePointerID),
			PositionX: 10,
			PositionY: 10,
		})
		c1 := hc.Counters()
		if c1.Layouts != c0.Layouts+1 || c1.Paints != c0.Paints {
			t.Fatalf("expected skipPaint flush: %+v -> %+v", c0, c1)
		}
		if box.cold.anim.channels[animChBg].phase != animDelayed {
			t.Fatalf("skipPaint must preserve committed animDelayed phase, got %v", box.cold.anim.channels[animChBg].phase)
		}
		if box.dirty&dirtyStyle == 0 {
			t.Fatal("expected skipPaint to mark dirtyStyle when delayed channel reached start boundary")
		}
		if err := pipe.lastVerifyErr; err != nil {
			t.Fatalf("skipPaint incremental verification failed: %v", err)
		}

		// Next painted frame advances cleanly and clears transitionAt.
		pipe.now = delayStart.Add(100 * time.Millisecond)
		hc.Frame()
		assertVerifyClean(t, hc)
		if !hc.liveTree().anim.delayWakes[box.id].transitionAt.IsZero() {
			t.Fatalf("expected transitionAt cleared after delayed bg started, got %v",
				hc.liveTree().anim.delayWakes[box.id].transitionAt)
		}
	})
}

func TestNonSpringZeroDisplacementSettlesWithoutPhantomMovingAndSpringKeepsVelocity(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)

	t.Run("non_spring_revert_during_delay_settles_with_zero_phantom_moving_or_layer", func(t *testing.T) {
		t.Parallel()
		scaleTarget := NewState(float32(1.5))
		bgRed := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			bg := blue
			if bgRed.Get(cx) {
				bg = red
			}
			return Div().Ref(boxRef).Style(
				NewStyle().Width(60).Height(40).Background(bg).
					ScaleEffect(scaleTarget.Get(cx)).
					Transition(200 * time.Millisecond).Delay(60 * time.Millisecond).Ease(Linear).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start delayed scale transition 1.5 -> 2.0 (in animDelayed; no layer, not Animating).
		scaleTarget.Set(2.0)
		hc.Frame()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		if box.cold == nil || box.cold.anim == nil || box.cold.anim.channels[animChScale].phase != animDelayed {
			t.Fatalf("expected delayed scale transition, got %+v", box.cold.anim)
		}

		// Still inside Delay (t=20ms): revert scale target back to 1.5 (from == to == 1.5).
		hc.Advance(20 * time.Millisecond)
		scaleTarget.Set(1.5)
		hc.Frame()
		assertVerifyClean(t, hc)

		if box.cold != nil && box.cold.anim != nil {
			t.Fatalf("non-spring zero-displacement revert during Delay must settle and clear anim, got %+v", box.cold.anim)
		}
		if nodeHasLiveMovingScale(box) || hc.Animating() || hasDedicatedDelayTimer(hc.win) {
			t.Fatalf("zero-displacement revert must not leave phantom moving/layer/delay timer: moving=%v anim=%v timer=%v",
				nodeHasLiveMovingScale(box), hc.Animating(), hasDedicatedDelayTimer(hc.win))
		}
		if sc := hc.pipeline().render.presentedScene(); len(sc.Layers) != 0 {
			t.Fatalf("zero-displacement revert must not promote scale layer, got %+v", sc.Layers)
		}

		// Also verify multi-channel coexistence: bg stays moving while scale reverts during Delay
		// so scale channel zeroes cleanly (matching full Oracle animChannelEqual).
		bgRed.Set(true)
		scaleTarget.Set(2.0)
		hc.Frame()
		assertVerifyClean(t, hc)
		hc.Advance(10 * time.Millisecond)
		scaleTarget.Set(1.5)
		hc.Frame()
		assertVerifyClean(t, hc)
		if box.cold == nil || box.cold.anim == nil || box.cold.anim.channels[animChScale] != (animChannel{}) {
			t.Fatalf("reverted scale channel alongside active bg must reset to zero animChannel, got %+v", box.cold.anim)
		}
		if nodeHasLiveMovingScale(box) {
			t.Fatal("reverted scale channel alongside active bg must not report nodeHasLiveMovingScale")
		}
	})

	t.Run("spring_nonzero_velocity_revert_to_current_value_preserves_momentum", func(t *testing.T) {
		t.Parallel()
		scaleTarget := NewState(float32(1.0))
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div().Ref(boxRef).Style(
				NewStyle().Width(60).Height(40).Background(blue).
					ScaleEffect(scaleTarget.Get(cx)).
					Transition(200 * time.Millisecond).Ease(Spring).Build(),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start spring 1.0 -> 2.0 and advance 40ms so channel has strong positive velocity.
		scaleTarget.Set(2.0)
		hc.Frame()
		hc.Advance(40 * time.Millisecond)
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		midScale, _, _ := nodeVisualEffect(box)
		if midScale <= 1.05 || midScale >= 1.95 {
			t.Fatalf("precondition failed: expected mid-flight spring scale, got %v", midScale)
		}

		// Retarget spring to exact current sampled value (from == to == midScale, curVel > 0).
		scaleTarget.Set(midScale)
		hc.Frame()
		assertVerifyClean(t, hc)

		if !nodeHasLiveMovingScale(box) || !hc.Animating() {
			t.Fatalf("spring with non-zero velocity at from==to must stay moving for inertia overshoot: liveMoving=%v animating=%v",
				nodeHasLiveMovingScale(box), hc.Animating())
		}

		// Advance 30ms: spring momentum must carry scale strictly above midScale before settling back.
		hc.Advance(30 * time.Millisecond)
		assertVerifyClean(t, hc)
		overshootScale, _, _ := nodeVisualEffect(box)
		if overshootScale <= midScale {
			t.Fatalf("expected spring velocity to overshoot midScale (%v), got %v", midScale, overshootScale)
		}

		// Settle completely back to midScale.
		hc.Advance(2 * time.Second)
		assertVerifyClean(t, hc)
		finalScale, _, _ := nodeVisualEffect(box)
		if !approxFloat32(finalScale, midScale, 1e-3) || nodeHasLiveMovingScale(box) {
			t.Fatalf("spring must settle cleanly to %v, got scale=%v moving=%v", midScale, finalScale, nodeHasLiveMovingScale(box))
		}
	})
}

func TestRollbackStyleAnimTxMarksFullDirtyForAllLiveDynEntries(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)

	for _, tc := range []struct {
		name       string
		hoverStyle Style
		verifyBase func(t *testing.T, box *RenderNode)
	}{
		{
			name:       "hover_width_100_to_200",
			hoverStyle: NewStyle().Width(200).Build(),
			verifyBase: func(t *testing.T, box *RenderNode) {
				t.Helper()
				if !approxFloat32(box.bounds.Width, 100, 0.5) {
					t.Fatalf("expected rolled-back width=100 after un-hover, got %v", box.bounds.Width)
				}
			},
		},
		{
			name:       "hover_hidden_true",
			hoverStyle: NewStyle().Hidden(true).Build(),
			verifyBase: func(t *testing.T, box *RenderNode) {
				t.Helper()
				if box.flags&flagHidden != 0 || !approxFloat32(box.bounds.Width, 100, 0.5) {
					t.Fatalf("expected visible width=100 after un-hover, flags=%v width=%v", box.flags, box.bounds.Width)
				}
			},
		},
		{
			name:       "hover_scale_effect_2",
			hoverStyle: NewStyle().ScaleEffect(2).Build(),
			verifyBase: func(t *testing.T, box *RenderNode) {
				t.Helper()
				es, er, active := nodeVisualEffect(box)
				if active || es != 1 || er != 0 {
					t.Fatalf("expected reset ScaleEffect(1) after un-hover, got scale=%v rot=%v active=%v", es, er, active)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			boxRef := NewRef()
			hc := newAnimManualHeadless(t, Div(
				Div().Ref(boxRef).Style(
					NewStyle().Width(100).Height(40).Background(blue).Hover(tc.hoverStyle).Build(),
				),
			).Style(NewStyle().Width(300).Height(100).Build()), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			box := resolveNodeByRef(hc, boxRef)
			tc.verifyBase(t, box)

			// Hover enters box and triggers pre-PONR panic AFTER Phase 3a layout wrote hover style to Taffy.
			pipe := hc.pipeline()
			pipe.beforePublishStepHook = func(step int) {
				if step == 2 {
					panic("pre-PONR panic during hover frame")
				}
			}
			panicked := false
			func() {
				defer func() {
					if recover() != nil {
						panicked = true
					}
				}()
				hc.SendPointer(corebridge.PointerInput{
					Phase:     corebridge.PointerPhaseMove,
					Type:      corebridge.PointerTypeMouse,
					Primary:   true,
					PointerID: int(MousePointerID),
					PositionX: 50,
					PositionY: 20,
				})
				hc.Frame()
			}()
			pipe.beforePublishStepHook = nil
			if !panicked {
				t.Fatal("expected pre-PONR panic")
			}
			const wantDirty = dirtyStyle | dirtyLayout | dirtySummary | dirtyPaint | dirtySemantics
			if box.dirty&wantDirty != wantDirty {
				t.Fatalf("rollbackStyleAnimTx must mark full dirty bits on rolled-back dynEntry, got %v want %v", box.dirty, wantDirty)
			}

			// Un-hover on next frame: Taffy/summary/paint must converge back to baseline with incremental verify clean.
			hc.SendPointer(corebridge.PointerInput{
				Phase:     corebridge.PointerPhaseMove,
				Type:      corebridge.PointerTypeMouse,
				Primary:   true,
				PointerID: int(MousePointerID),
				PositionX: 280,
				PositionY: 90,
			})
			hc.Frame()
			assertVerifyClean(t, hc)
			tc.verifyBase(t, box)
		})
	}
}

func TestRollbackStyleAnimTxPreservesScrollabilityWithoutStaleFallback(t *testing.T) {
	t.Parallel()
	bgStyle := NewStyle().Width(100).Height(60).Background(testRGB(0.2, 0.4, 0.8)).Build()
	scrollYStyle := NewStyle().OverflowYScroll().Build()
	overflowHiddenStyle := NewStyle().OverflowHidden().Build()

	t.Run("scrollable_static_to_multistyle_chain_preserves_scroll_state", func(t *testing.T) {
		t.Parallel()
		useChain := NewState(false)
		boxRef := NewRef()
		ctrl := NewScrollController()
		onScrollCalls := 0

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			d := Div(
				Div().Style(NewStyle().Width(100).Height(300).Build()),
			).Ref(boxRef).ScrollController(ctrl).OnScroll(func(*Cx, ScrollInfo) {
				onScrollCalls++
			})
			if useChain.Get(cx) {
				// s0 has no scroll, s1 adds OverflowYScroll: scrollability unchanged (hasScrollSnap == false).
				return d.Style(bgStyle).Style(scrollYStyle)
			}
			return d.Style(NewStyle().Width(100).Height(60).OverflowYScroll().Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		hc.Run(func(any) {
			ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 120, ScrollOptions{})
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		sc := box.scrollCold()
		if sc == nil || !approxFloat32(sc.offset.Y, 120, 0.5) || sc.max.Y <= 0 {
			t.Fatalf("unexpected pre-panic scroll state: %+v", sc)
		}
		prevMax := sc.max.Y
		callsBefore := onScrollCalls

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic switching scrollable static to multi-style chain")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			useChain.Set(true)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		if box.flags&flagScrollable == 0 || sc.offset.Y != 120 || sc.max.Y != prevMax {
			t.Fatalf("rollback corrupted scrollable node: flags=%v offset=%+v max=%+v want maxY=%v",
				box.flags, sc.offset, sc.max, prevMax)
		}
		if onScrollCalls != callsBefore {
			t.Fatalf("rollback triggered spurious OnScroll calls: %d -> %d", callsBefore, onScrollCalls)
		}

		hc.Frame()
		assertVerifyClean(t, hc)
		if box.flags&flagScrollable == 0 || !approxFloat32(sc.offset.Y, 120, 0.5) {
			t.Fatalf("post-recovery scroll state mismatch: flags=%v offset=%+v", box.flags, sc.offset)
		}
	})

	t.Run("non_scrollable_static_to_override_chain_stays_non_scrollable", func(t *testing.T) {
		t.Parallel()
		useChain := NewState(false)
		boxRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			d := Div(
				Div().Style(NewStyle().Width(100).Height(300).Build()),
			).Ref(boxRef)
			if useChain.Get(cx) {
				// s0 has OverflowYScroll, s1 overrides to OverflowHidden: effectively non-scrollable (hasScrollSnap == false).
				return d.Style(NewStyle().Width(100).Height(60).OverflowYScroll().Build()).Style(overflowHiddenStyle)
			}
			return d.Style(NewStyle().Width(100).Height(60).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		box := resolveNodeByRef(hc, boxRef)
		if box.flags&flagScrollable != 0 || box.scrollCold() != nil {
			t.Fatalf("precondition failed: expected non-scrollable box, flags=%v sc=%+v", box.flags, box.scrollCold())
		}

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic switching non-scrollable static to override chain")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			useChain.Set(true)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		if box.flags&flagScrollable != 0 || box.scrollCold() != nil {
			t.Fatalf("rollback falsely marked non-scrollable node scrollable: flags=%v sc=%+v", box.flags, box.scrollCold())
		}

		hc.Frame()
		assertVerifyClean(t, hc)
		if box.flags&flagScrollable != 0 {
			t.Fatalf("post-recovery node must remain non-scrollable, flags=%v", box.flags)
		}
	})
}

func TestResolveStaticNodeStyleScrollRollbackRestoresClipsFlag(t *testing.T) {
	t.Parallel()
	makeVisible := NewState(false)
	boxRef := NewRef()
	ctrl := NewScrollController()

	hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
		sb := NewStyle().Width(100).Height(60)
		if makeVisible.Get(cx) {
			sb.Opacity(0.4)
		} else {
			sb.OverflowYScroll().Opacity(0.8)
		}
		return Div(
			Div().Style(NewStyle().Width(100).Height(300).Build()),
		).Ref(boxRef).ScrollController(ctrl).Style(sb.Build())
	}), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	hc.Run(func(any) {
		ctrl.ScrollToY(hc.win.pipeline.tree.baseCx(), 100, ScrollOptions{})
	})
	hc.Settle()
	assertVerifyClean(t, hc)

	box := resolveNodeByRef(hc, boxRef)
	if box.flags&flagScrollable == 0 || box.flags&flagClips == 0 || !approxFloat32(box.opacity, 0.8, 1e-4) {
		t.Fatalf("precondition failed: flags=%v opacity=%v", box.flags, box.opacity)
	}

	pipe := hc.pipeline()
	pipe.beforePublishStepHook = func(step int) {
		if step == 2 {
			panic("pre-PONR panic on static OverflowYScroll -> OverflowVisible")
		}
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		makeVisible.Set(true)
		hc.Frame()
	}()
	pipe.beforePublishStepHook = nil
	if !panicked {
		t.Fatal("expected pre-PONR panic")
	}
	if box.flags&flagScrollable == 0 || box.flags&flagClips == 0 {
		t.Fatalf("rollback must preserve flagScrollable => flagClips invariant: flags=%v", box.flags)
	}
	if !approxFloat32(box.opacity, 0.8, 1e-4) {
		t.Fatalf("rollback must restore pre-frame opacity=0.8, got %v", box.opacity)
	}
	if sc := box.scrollCold(); sc == nil || !approxFloat32(sc.offset.Y, 100, 0.5) {
		t.Fatalf("rollback must preserve scroll offset=100, got %+v", sc)
	}

	makeVisible.Set(false)
	hc.Frame()
	assertVerifyClean(t, hc)
	if box.flags&flagScrollable == 0 || box.flags&flagClips == 0 {
		t.Fatalf("post-recovery node must retain flagScrollable & flagClips: flags=%v", box.flags)
	}
}

func TestStyleRollbackHotFlagsFocusExcludedUnwindAndRestart(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)

	t.Run("unwindPresentFailure_restores_flagFocusExcluded", func(t *testing.T) {
		t.Parallel()
		exclude := NewState(false)
		dynRef := NewRef()
		leafRef := NewRef()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div(
					Div().Ref(leafRef).Focusable(true).Style(
						NewStyle().Width(40).Height(20).Background(blue).Hover(NewStyle().Background(red).Build()).Build(),
					),
				).Ref(dynRef).Style(
					NewStyle().Width(80).Height(40).Background(blue).Hover(NewStyle().Background(red).Build()).Build(),
				),
			).ExcludeFocus(exclude.Get(cx)).Style(NewStyle().Width(120).Height(80).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		dynNode := resolveNodeByRef(hc, dynRef)
		leafNode := resolveNodeByRef(hc, leafRef)
		if dynNode.flags&flagFocusExcluded != 0 || leafNode.flags&flagFocusExcluded != 0 {
			t.Fatalf("precondition failed: expected flagFocusExcluded clear, dyn=%#x leaf=%#x", dynNode.flags, leafNode.flags)
		}

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic after Phase 2 wrote flagFocusExcluded")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			exclude.Set(true)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		if dynNode.flags&flagFocusExcluded != 0 || leafNode.flags&flagFocusExcluded != 0 {
			t.Fatalf("unwindPresentFailure must restore flagFocusExcluded via styleRollbackHotFlags: dyn=%#x leaf=%#x",
				dynNode.flags, leafNode.flags)
		}

		// Reverting to false and then toggling to true must both converge cleanly with incremental Oracle.
		exclude.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)
		if dynNode.flags&flagFocusExcluded != 0 || leafNode.flags&flagFocusExcluded != 0 {
			t.Fatalf("expected flagFocusExcluded clear after revert, dyn=%#x leaf=%#x", dynNode.flags, leafNode.flags)
		}
		exclude.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)
		if dynNode.flags&flagFocusExcluded == 0 || leafNode.flags&flagFocusExcluded == 0 {
			t.Fatalf("expected flagFocusExcluded propagated after commit, dyn=%#x leaf=%#x", dynNode.flags, leafNode.flags)
		}
	})

	t.Run("same_frame_restart_preserves_flagFocusExcluded_baseline_diff_and_inhFocusExcluded", func(t *testing.T) {
		t.Parallel()
		exclude := NewState(false)
		boom := NewState(false)
		dynRef := NewRef()
		leafRef := NewRef()
		panicSrc := NewComputed(func(rc ReadContext) Color {
			if boom.Get(rc) {
				panic(errors.New("phase2 paintBindings boom"))
			}
			return blue
		})

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			return Div(
				Div(
					ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
								Background: panicSrc,
							})
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(20).Height(20).Background(red).Build())
						},
					),
					Div().Ref(leafRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Background(blue).Build()),
				).Ref(dynRef).ExcludeFocus(exclude.Get(cx)).Style(
					NewStyle().Width(80).Height(40).Background(blue).Hover(NewStyle().Background(red).Build()).Build(),
				),
			).Style(NewStyle().Width(120).Height(80).Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		dynNode := resolveNodeByRef(hc, dynRef)
		leafNode := resolveNodeByRef(hc, leafRef)
		if dynNode.flags&flagFocusExcluded != 0 || leafNode.flags&flagFocusExcluded != 0 {
			t.Fatalf("precondition failed: dyn=%#x leaf=%#x", dynNode.flags, leafNode.flags)
		}

		// Same frame: dynNode enters Phase 2 Pass 1 (sets flagFocusExcluded), then child ErrorBoundary panics
		// in Phase 2 before leafNode is visited; recovery restarts Phase 2 over dynNode within the same styleTx.
		exclude.Set(true)
		boom.Set(true)
		hc.Frame()
		assertVerifyClean(t, hc)

		if dynNode.flags&flagFocusExcluded == 0 || leafNode.flags&flagFocusExcluded == 0 {
			t.Fatalf("same-frame restart must preserve flagFocusExcluded diff and inhFocusExcluded to leaf: dyn=%#x leaf=%#x",
				dynNode.flags, leafNode.flags)
		}

		// Direct baseline check inside an active styleTx: mutating n.flags |= flagFocusExcluded after ensureDynEntry
		// must still report pre-frame flagFocusExcluded == 0 via resolveDynamicPrevBaseline.
		pipe := hc.pipeline()
		dynNode.flags &^= flagFocusExcluded
		pipe.beginStyleAnimTx()
		entry := pipe.styleTx.ensureDynEntry(dynNode)
		dynNode.flags |= flagFocusExcluded
		_, _, _, _, _, _, _, prevFlags, _, _ := pipe.resolveDynamicPrevBaseline(dynNode, dynNode.cold.dynStyle, entry)
		pipe.clearStyleAnimTx()
		if prevFlags&flagFocusExcluded != 0 {
			t.Fatalf("resolveDynamicPrevBaseline leaked Pass 1 flagFocusExcluded mutation: prevFlags=%#x", prevFlags)
		}
		dynNode.flags |= flagFocusExcluded
	})
}

func TestStyleRollbackDerivedFlagRedactedUnwindAndRestart(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)

	cases := []struct {
		name           string
		initialPrivate bool
	}{
		{name: "private_true_to_false", initialPrivate: true},
		{name: "private_false_to_true", initialPrivate: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			isPrivate := NewState(tc.initialPrivate)
			boomInner := NewState(false)
			dynRef := NewRef()
			panicSrc := NewComputed(func(rc ReadContext) Color {
				if boomInner.Get(rc) {
					panic(errors.New("inner phase2 boom"))
				}
				return blue
			})

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						panic(errors.New("outer failed boundary"))
					},
					func(error, func()) Element {
						box := Div(
							ErrorBoundary(
								func(*Cx) Element {
									return Div().Style(NewStyle().Width(16).Height(16).Build()).Paint(PaintBindings{
										Background: panicSrc,
									})
								},
								func(error, func()) Element {
									return Div().Style(NewStyle().Width(16).Height(16).Background(red).Build())
								},
							),
						).Ref(dynRef).Style(
							NewStyle().Width(80).Height(40).Background(blue).Hover(NewStyle().Background(red).Build()).Build(),
						)
						if isPrivate.Get(cx) {
							box.Private()
						}
						return Div(box).Style(NewStyle().Width(120).Height(80).Build())
					},
				)
			}), true)
			hc.Settle()
			assertVerifyClean(t, hc)

			assertRedactedInvariant := func(label string, n *RenderNode, wantPrivate bool) {
				t.Helper()
				if n.flags&flagInErrorFallback == 0 {
					t.Fatalf("%s: expected flagInErrorFallback set, flags=%#x", label, n.flags)
				}
				gotPrivate := n.flags&flagPrivate != 0
				gotRedacted := n.flags&flagRedacted != 0
				if gotPrivate != wantPrivate || gotRedacted != wantPrivate {
					t.Fatalf("%s: got private=%v redacted=%v, want both %v (flags=%#x)",
						label, gotPrivate, gotRedacted, wantPrivate, n.flags)
				}
			}

			dynNode := resolveNodeByRef(hc, dynRef)
			assertRedactedInvariant("initial", dynNode, tc.initialPrivate)

			// 1. Pre-PONR step 2 panic triggers unwindPresentFailure: restoreRolledBackDynEntry
			// must restore flagPrivate and recompute derived flagRedacted == (flagPrivate && flagInErrorFallback).
			pipe := hc.pipeline()
			pipe.beforePublishStepHook = func(step int) {
				if step == 2 {
					panic("pre-PONR panic after Phase 2 toggled Private inside failed ErrorBoundary")
				}
			}
			panicked := false
			func() {
				defer func() {
					if recover() != nil {
						panicked = true
					}
				}()
				isPrivate.Set(!tc.initialPrivate)
				hc.Frame()
			}()
			pipe.beforePublishStepHook = nil
			if !panicked {
				t.Fatal("expected pre-PONR panic")
			}
			assertRedactedInvariant("post_unwind", dynNode, tc.initialPrivate)

			// 2. Direct active-styleTx resolveDynamicPrevBaseline check: mutating flagPrivate/flagRedacted
			// after ensureDynEntry must still report pre-frame derived flagRedacted == (flagPrivate && flagInErrorFallback).
			pipe.beginStyleAnimTx()
			entry := pipe.styleTx.ensureDynEntry(dynNode)
			updateFlag(&dynNode.flags, flagPrivate, !tc.initialPrivate)
			updateFlag(&dynNode.flags, flagRedacted, !tc.initialPrivate)
			_, _, _, _, _, _, _, prevFlags, _, _ := pipe.resolveDynamicPrevBaseline(dynNode, dynNode.cold.dynStyle, entry)
			pipe.clearStyleAnimTx()
			// Restore live node flags back to rolled-back baseline before resuming frames.
			updateFlag(&dynNode.flags, flagPrivate, tc.initialPrivate)
			updateFlag(&dynNode.flags, flagRedacted, tc.initialPrivate)
			if (prevFlags&flagPrivate != 0) != tc.initialPrivate || (prevFlags&flagRedacted != 0) != tc.initialPrivate {
				t.Fatalf("resolveDynamicPrevBaseline leaked derived flagRedacted: prevFlags=%#x wantPrivate=%v", prevFlags, tc.initialPrivate)
			}

			// 3. Same-frame restart under active styleTx when inner ErrorBoundary panics in Phase 2.
			boomInner.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)
			assertRedactedInvariant("post_same_frame_restart", dynNode, !tc.initialPrivate)

			// 4. Reverting back must also keep incremental Oracle clean and invariant intact.
			isPrivate.Set(tc.initialPrivate)
			hc.Frame()
			assertVerifyClean(t, hc)
			assertRedactedInvariant("post_revert", dynNode, tc.initialPrivate)
		})
	}
}

func TestCommitOverlayTxDoesNotResurrectDeadOverlayAnimAfterPaintRecovery(t *testing.T) {
	t.Parallel()
	red := testRGB(0.9, 0.1, 0.1)

	cases := []struct {
		name      string
		delayed   bool
		emptyRoot bool
	}{
		{name: "stillMoving_removed_by_fallback", delayed: false, emptyRoot: false},
		{name: "delayWakeAt_removed_by_fallback", delayed: true, emptyRoot: false},
		{name: "empty_root_fallback_does_not_resurrect", delayed: false, emptyRoot: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			boom := NewState(false)
			tick := NewState(0)
			var ovAnim Animated[float32]

			hc := newTestCore(t, Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(ecx *Cx) Element {
						shouldPanic := boom.Get(ecx)
						return Column(
							Overlay(OverlaySpec{
								Content: func(ocx *Cx) Element {
									_ = tick.Get(ocx)
									if tc.delayed {
										ovAnim.AnimateTo(ocx, 100, Timing{}.Delay(200*time.Millisecond).Duration(300*time.Millisecond).Ease(Linear))
									} else {
										ovAnim.AnimateTo(ocx, 100, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
									}
									_ = ovAnim.Value(ocx)
									return Div().ID("ov-body").Style(NewStyle().Width(50).Height(30).Build())
								},
							}),
							Canvas(func(p *Painter) {
								if shouldPanic {
									panic(errors.New("paint phase boom after overlay reconcile"))
								}
							}).Style(NewStyle().Width(40).Height(20).Build()),
						)
					},
					func(error, func()) Element {
						if tc.emptyRoot {
							return nil
						}
						return Div().ID("fb-body").Style(NewStyle().Width(60).Height(30).Background(red).Build())
					},
				)
			}), withSize(320, 200), withVerifyIncremental(true))
			hc.Settle()
			assertVerifyClean(t, hc)

			pipe := hc.pipeline()
			if tc.delayed {
				if len(pipe.tree.anim.delayWakes) != 1 {
					t.Fatalf("precondition failed: want 1 overlay delayWake, got %d", len(pipe.tree.anim.delayWakes))
				}
			} else {
				if len(pipe.tree.anim.reconcileIDs) != 1 || !hc.Animating() {
					t.Fatalf("precondition failed: want 1 overlay reconcileID & animating=true, got len=%d animating=%v",
						len(pipe.tree.anim.reconcileIDs), hc.Animating())
				}
			}

			// Same frame: Pass 1 re-runs overlay reconcile (staging deferredAnimOps), then Phase 4
			// Canvas paint panics and outer ErrorBoundary switches to fallback without the Overlay.
			tick.Set(1)
			boom.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)

			if len(pipe.tree.anim.reconcileIDs) != 0 || len(pipe.tree.anim.delayWakes) != 0 {
				t.Fatalf("commitOverlayTx resurrected dead overlay anim state: reconcileIDs=%d delayWakes=%d",
					len(pipe.tree.anim.reconcileIDs), len(pipe.tree.anim.delayWakes))
			}
			if hc.Animating() || hc.hasPendingSettleWork() {
				t.Fatalf("window must stay idle after dead overlay removal: animating=%v pending=%v",
					hc.Animating(), hc.hasPendingSettleWork())
			}
		})
	}

	t.Run("rollbackOverlayPublishTx_clears_inactive_and_marks_live_dirty", func(t *testing.T) {
		t.Parallel()
		ov1Open := NewState(true)
		ov2Tick := NewState(0)
		var ov1Anim Animated[float32]
		var ov2Anim Animated[float32]

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			var c1 func(*Cx) Element
			if ov1Open.Get(cx) {
				c1 = func(ocx *Cx) Element {
					ov1Anim.AnimateTo(ocx, 100, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
					_ = ov1Anim.Value(ocx)
					return Div().ID("ov1").Style(NewStyle().Width(40).Height(20).Build())
				}
			}
			c2 := func(ocx *Cx) Element {
				_ = ov2Tick.Get(ocx)
				ov2Anim.AnimateTo(ocx, 100, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
				_ = ov2Anim.Value(ocx)
				return Div().ID("ov2").Style(NewStyle().Width(40).Height(20).Build())
			}
			return Column(
				Overlay(OverlaySpec{Content: c1}),
				Overlay(OverlaySpec{Content: c2}),
			)
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		pipe := hc.pipeline()
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("pre-PONR panic with one dismissed and one live overlay")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			ov1Open.Set(false)
			ov2Tick.Set(1)
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR panic")
		}
		if len(pipe.tree.anim.reconcileIDs) != 1 {
			t.Fatalf("expected only live overlay reconcileID retained after rollback, got %d", len(pipe.tree.anim.reconcileIDs))
		}
		hc.Frame()
		assertVerifyClean(t, hc)
	})
}

func TestSameFrameRecoveryGlobalKeyRemovesPaintBindingsClearsPaintAnim(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	green := testRGB(0.1, 0.8, 0.2)
	red := testRGB(0.9, 0.1, 0.1)

	cases := []struct {
		name            string
		delayed         bool
		dynamicFallback bool
	}{
		{name: "moving_to_static_fallback", delayed: false, dynamicFallback: false},
		{name: "moving_to_dynamic_no_paint_fallback", delayed: false, dynamicFallback: true},
		{name: "delay_to_static_fallback", delayed: true, dynamicFallback: false},
		{name: "delay_to_dynamic_no_paint_fallback", delayed: true, dynamicFallback: true},
	}

	// Phase 1 recovery: ErrorBoundary build panic preserves oldChildren during rollbackBoundarySubtree,
	// so fallback reuses the exact same GlobalKey NodeID while removing PaintBindings (hitting clearNodePaintSub).
	for _, tc := range cases {
		t.Run("phase1_globalkey_reuse_"+tc.name, func(t *testing.T) {
			t.Parallel()
			gk := NewGlobalKey()
			gkRef := NewRef()
			boom := NewState(false)
			var colAnim Animated[Color]

			hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(ecx *Cx) Element {
						if boom.Get(ecx) {
							panic(errors.New("phase1 boom before fallback reuses GlobalKey"))
						}
						return Div().GlobalKey(gk).Ref(gkRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
							Background: &colAnim,
						})
					},
					func(error, func()) Element {
						st := NewStyle().Width(50).Height(30).Background(green)
						if tc.dynamicFallback {
							st = st.Hover(NewStyle().Background(red).Build())
						}
						return Div().GlobalKey(gk).Ref(gkRef).Style(st.Build())
					},
				)
			}), true)
			hc.win.Run(func(*Cx) {
				colAnim.Set(blue)
			})
			hc.Settle()
			assertVerifyClean(t, hc)

			origNode := resolveNodeByRef(hc, gkRef)
			if origNode == nil || !origNode.hasPaintBindings() {
				t.Fatalf("precondition failed: expected GlobalKey node with PaintBindings, got %+v", origNode)
			}
			origID := origNode.id

			hc.win.Run(func(cx *Cx) {
				if tc.delayed {
					colAnim.AnimateTo(cx, red, Timing{}.Delay(200*time.Millisecond).Duration(300*time.Millisecond).Ease(Linear))
				} else {
					colAnim.AnimateTo(cx, red, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
				}
			})
			hc.Frame()
			assertVerifyClean(t, hc)
			pipe := hc.pipeline()
			if tc.delayed {
				if len(pipe.tree.anim.delayWakes) != 1 {
					t.Fatalf("precondition failed: want 1 paint delayWake, got %d", len(pipe.tree.anim.delayWakes))
				}
			} else if len(pipe.tree.anim.paintIDs) != 1 {
				t.Fatalf("precondition failed: want 1 paintID, got %d", len(pipe.tree.anim.paintIDs))
			}

			boom.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)

			afterNode := resolveNodeByRef(hc, gkRef)
			if afterNode == nil || afterNode.id != origID {
				t.Fatalf("expected GlobalKey node reused across Phase 1 recovery: origID=%d after=%+v", origID, afterNode)
			}
			if afterNode.hasPaintBindings() {
				t.Fatal("reused GlobalKey fallback node must not have PaintBindings")
			}
			if len(pipe.tree.anim.paintIDs) != 0 || len(pipe.tree.anim.delayWakes) != 0 {
				t.Fatalf("stale paint anim leaked after Phase 1 GlobalKey removed PaintBindings: paintIDs=%d delayWakes=%d",
					len(pipe.tree.anim.paintIDs), len(pipe.tree.anim.delayWakes))
			}
			if hc.Animating() || hc.hasPendingSettleWork() {
				t.Fatalf("window must report idle after PaintBindings removal: animating=%v pending=%v",
					hc.Animating(), hc.hasPendingSettleWork())
			}
			if nextAt, hasNext := hc.win.timers.peekNextAt(); hasNext && !nextAt.IsZero() {
				t.Fatalf("unexpected residual delay wake timer at %v", nextAt)
			}

			hc.Advance(250 * time.Millisecond)
			assertVerifyClean(t, hc)
			if len(pipe.tree.anim.paintIDs) != 0 || len(pipe.tree.anim.delayWakes) != 0 || hc.Animating() {
				t.Fatalf("stale paint anim reappeared after advance: paintIDs=%d delayWakes=%d animating=%v",
					len(pipe.tree.anim.paintIDs), len(pipe.tree.anim.delayWakes), hc.Animating())
			}
		})
	}

	// Phase 4 Paint recovery: Pass 1 Phase 2 stages moving/delay entries into styleTx.paintAnimPool,
	// then Phase 4 panic recovers to fallback without PaintBindings; commitPaintAnimPool must clear them.
	for _, tc := range cases {
		t.Run("phase4_paint_recovery_"+tc.name, func(t *testing.T) {
			t.Parallel()
			gk := NewGlobalKey()
			gkRef := NewRef()
			boom := NewState(false)
			var colAnim Animated[Color]

			hc := newTestCore(t, Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(ecx *Cx) Element {
						shouldPanic := boom.Get(ecx)
						return Column(
							Div().GlobalKey(gk).Ref(gkRef).Style(NewStyle().Width(50).Height(30).Build()).Paint(PaintBindings{
								Background: &colAnim,
							}),
							Canvas(func(p *Painter) {
								if shouldPanic {
									panic(errors.New("paint phase boom after paintBindings eval"))
								}
							}).Style(NewStyle().Width(40).Height(20).Build()),
						)
					},
					func(error, func()) Element {
						st := NewStyle().Width(50).Height(30).Background(green)
						if tc.dynamicFallback {
							st = st.Hover(NewStyle().Background(red).Build())
						}
						return Div().GlobalKey(gk).Ref(gkRef).Style(st.Build())
					},
				)
			}), withSize(320, 200), withVerifyIncremental(true))
			hc.win.Run(func(*Cx) {
				colAnim.Set(blue)
			})
			hc.Settle()
			assertVerifyClean(t, hc)

			hc.win.Run(func(cx *Cx) {
				if tc.delayed {
					colAnim.AnimateTo(cx, red, Timing{}.Delay(200*time.Millisecond).Duration(300*time.Millisecond).Ease(Linear))
				} else {
					colAnim.AnimateTo(cx, red, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
				}
			})
			boom.Set(true)
			hc.Frame()
			assertVerifyClean(t, hc)

			afterNode := resolveNodeByRef(hc, gkRef)
			if afterNode == nil || afterNode.hasPaintBindings() {
				t.Fatalf("fallback node must exist without PaintBindings, got %+v", afterNode)
			}
			pipe := hc.pipeline()
			if len(pipe.tree.anim.paintIDs) != 0 || len(pipe.tree.anim.delayWakes) != 0 {
				t.Fatalf("stale paint anim leaked after Phase 4 recovery: paintIDs=%d delayWakes=%d",
					len(pipe.tree.anim.paintIDs), len(pipe.tree.anim.delayWakes))
			}
			if hc.Animating() || hc.hasPendingSettleWork() {
				t.Fatalf("window must report idle after Phase 4 recovery: animating=%v pending=%v",
					hc.Animating(), hc.hasPendingSettleWork())
			}
			if nextAt, hasNext := hc.win.timers.peekNextAt(); hasNext && !nextAt.IsZero() {
				t.Fatalf("unexpected residual delay wake timer at %v", nextAt)
			}

			hc.Advance(250 * time.Millisecond)
			assertVerifyClean(t, hc)
			if len(pipe.tree.anim.paintIDs) != 0 || len(pipe.tree.anim.delayWakes) != 0 || hc.Animating() {
				t.Fatalf("stale paint anim reappeared after advance: paintIDs=%d delayWakes=%d animating=%v",
					len(pipe.tree.anim.paintIDs), len(pipe.tree.anim.delayWakes), hc.Animating())
			}
		})
	}

	t.Run("skipPaint_and_live_without_paintBindings_commitPaintAnimPool", func(t *testing.T) {
		t.Parallel()
		hasPaint := NewState(true)
		boxRef := NewRef()
		var colAnim Animated[Color]

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			d := Div().Ref(boxRef).Style(
				NewStyle().Width(50).Height(30).Background(green).Hover(NewStyle().Background(red).Build()).Build(),
			)
			if hasPaint.Get(cx) {
				d = d.Paint(PaintBindings{Background: &colAnim})
			}
			return d
		}), true)
		hc.win.Run(func(*Cx) {
			colAnim.Set(blue)
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		// Exercise skipPaint deferStyleAnimTxForSkipPaint -> commitPaintAnimPool live path.
		hc.win.Run(func(cx *Cx) {
			colAnim.AnimateTo(cx, red, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
		})
		hc.win.pipeline.executeFramePipeline(hc.app, true)
		pipe := hc.pipeline()
		if len(pipe.tree.anim.paintIDs) != 1 {
			t.Fatalf("expected 1 paintID after skipPaint frame, got %d", len(pipe.tree.anim.paintIDs))
		}

		// Remove PaintBindings on live dynamic node, then verify commitPaintAnimPool clears
		// any stale staged moving/delay entry for a live node with !hasPaintBindings().
		hasPaint.Set(false)
		hc.Frame()
		assertVerifyClean(t, hc)

		n := resolveNodeByRef(hc, boxRef)
		if n == nil || n.hasPaintBindings() || n.paintSubscriber() == nil {
			t.Fatalf("precondition failed: want live dynamic node without PaintBindings, got n=%v", n)
		}
		tree := hc.liveTree()
		tree.anim.setPaintMoving(n.id, true)
		tree.anim.setDelayWake(n.id, delaySlotPaint, pipe.now.Add(100*time.Millisecond))
		commitPaintAnimPool(tree, map[NodeID]paintAnimTxEntry{
			n.id: {moving: true, delayAt: pipe.now.Add(100 * time.Millisecond)},
		})
		if len(tree.anim.paintIDs) != 0 || len(tree.anim.delayWakes) != 0 {
			t.Fatalf("commitPaintAnimPool must clear paint anim for live node without PaintBindings: paintIDs=%d delayWakes=%d",
				len(tree.anim.paintIDs), len(tree.anim.delayWakes))
		}

		// Also verify markAnimationConsumersDirty prunes stale paintID when !n.hasPaintBindings()
		// even while dynStyle.paintSub remains non-nil.
		tree.anim.setPaintMoving(n.id, true)
		tree.markAnimationConsumersDirty()
		if _, exists := tree.anim.paintIDs[n.id]; exists {
			t.Fatalf("markAnimationConsumersDirty failed to prune stale paintID for node without PaintBindings")
		}
	})
}

type motionOverridePlatform struct {
	sysEnvRichPlatform
	forcedMode       platform.MotionMode
	forcedProbeCalls int
	onForcedMotion   func()
}

func (p *motionOverridePlatform) MotionMode(forceReduction bool) platform.MotionMode {
	if forceReduction {
		p.mu.Lock()
		p.forcedProbeCalls++
		hook := p.onForcedMotion
		mode := p.forcedMode
		p.mu.Unlock()
		if hook != nil {
			hook()
		}
		return mode
	}
	p.mu.Lock()
	mode := p.snap.MotionMode
	p.mu.Unlock()
	return mode
}

func TestSystemPreferencesReducedMotionSyncsAnimAndTransitionMotionMode(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	red := testRGB(0.9, 0.1, 0.1)

	t.Run("platform_prefs_three_state_and_overrides_drive_transitions_and_animated", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		plat := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{
				MotionMode: platform.MotionFull,
			},
		}
		app.attachPlatform(plat)

		active := NewState(false)
		boxRef := NewRef()
		var moveAnim Animated[float32]
		var colorAnim Animated[Color]
		moveSettled := 0
		colorSettled := 0
		var gotMove float32
		var gotColor Color

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:                  app,
			Width:                200,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				gotMove = moveAnim.Value(cx)
				gotColor = colorAnim.Value(cx)
				st := NewStyle().Width(60).Height(30).
					Background(blue).ScaleEffect(1).
					Transition(200 * time.Millisecond).Ease(Linear)
				if active.Get(cx) {
					st = st.Background(red).ScaleEffect(2)
				}
				return Div().Ref(boxRef).Style(st.Build())
			}),
		})
		defer hc.Close()
		hc.win.Run(func(*Cx) {
			moveAnim.Set(0)
			colorAnim.Set(blue)
		})
		hc.Settle()
		assertVerifyClean(t, hc)

		// Start both Movement (ScaleEffect + Animated[float32]) and AllMotion (Background + Animated[Color]) animations.
		active.Set(true)
		hc.win.Run(func(cx *Cx) {
			moveAnim.AnimateTo(cx, 100, Timing{}.Duration(200*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) {
				moveSettled++
			})
			colorAnim.AnimateTo(cx, red, Timing{}.Duration(200*time.Millisecond).Ease(Linear)).OnSettled(func(*Cx) {
				colorSettled++
			})
		})
		hc.Frame()
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)
		gotScale, _, _ := nodeVisualEffect(box)
		if !approxFloat32(gotScale, 1.25, 0.05) {
			t.Fatalf("expected ScaleEffect mid-flight ~1.25 under MotionFull, got %v", gotScale)
		}
		if !approxFloat32(gotMove, 25, 3) || !approxFloat32(gotColor.r, 0.3, 0.05) {
			t.Fatalf("expected Animated mid-flight under MotionFull: move=%v color=%+v", gotMove, gotColor)
		}

		// OS switches to MotionWithoutMovement: movement snaps immediately, colors keep interpolating.
		plat.mu.Lock()
		plat.snap.MotionMode = platform.MotionWithoutMovement
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		app.drainPost()
		if !app.ReducedMotion() || app.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("platform MotionWithoutMovement did not sync app.motion.mode: rm=%v mode=%v", app.ReducedMotion(), app.motion.mode)
		}
		hc.Advance(50 * time.Millisecond)
		assertVerifyClean(t, hc)
		gotScale, _, _ = nodeVisualEffect(box)
		if !approxFloat32(gotScale, 2.0, 1e-4) || !approxFloat32(gotMove, 100, 1e-3) || moveSettled != 1 {
			t.Fatalf("MotionWithoutMovement must snap movement channels: scale=%v move=%v settled=%d",
				gotScale, gotMove, moveSettled)
		}
		if !approxFloat32(box.cold.dynStyle.resolved.bg.R, 0.5, 0.06) || colorSettled != 0 {
			t.Fatalf("MotionWithoutMovement must keep color transitions interpolating: bg=%+v colorSettled=%d",
				box.cold.dynStyle.resolved.bg, colorSettled)
		}

		// OS switches to MotionInstant: color transitions and Animated[Color] also snap immediately.
		plat.mu.Lock()
		plat.snap.MotionMode = platform.MotionInstant
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		app.drainPost()
		if !app.ReducedMotion() || app.motion.mode != platform.MotionInstant {
			t.Fatalf("platform MotionInstant did not sync app.motion.mode: rm=%v mode=%v", app.ReducedMotion(), app.motion.mode)
		}
		hc.Frame()
		assertVerifyClean(t, hc)
		if !approxFloat32(box.cold.dynStyle.resolved.bg.R, 0.9, 1e-3) || !approxFloat32(gotColor.r, 0.9, 1e-3) || colorSettled != 1 {
			t.Fatalf("MotionInstant must snap color channels and settle once: bg=%+v color=%+v settled=%d",
				box.cold.dynStyle.resolved.bg, gotColor, colorSettled)
		}

		// SetReducedMotionOverride(false) forces MotionFull even while OS reports MotionInstant.
		app.SetReducedMotionOverride(false)
		if app.ReducedMotion() || app.motion.mode != platform.MotionFull {
			t.Fatalf("SetReducedMotionOverride(false) failed to force MotionFull: rm=%v mode=%v", app.ReducedMotion(), app.motion.mode)
		}
		active.Set(false)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		gotScale, _, _ = nodeVisualEffect(box)
		if !approxFloat32(gotScale, 1.5, 0.06) {
			t.Fatalf("expected ScaleEffect mid-flight ~1.5 under override(false), got %v", gotScale)
		}

		// ClearReducedMotionOverride() restores OS MotionInstant and snaps the running transition.
		app.ClearReducedMotionOverride()
		if !app.ReducedMotion() || app.motion.mode != platform.MotionInstant {
			t.Fatalf("ClearReducedMotionOverride did not restore OS MotionInstant: rm=%v mode=%v", app.ReducedMotion(), app.motion.mode)
		}
		hc.Frame()
		assertVerifyClean(t, hc)
		gotScale, _, _ = nodeVisualEffect(box)
		if !approxFloat32(gotScale, 1.0, 1e-4) {
			t.Fatalf("ClearReducedMotionOverride to MotionInstant must snap ScaleEffect to 1.0, got %v", gotScale)
		}
	})

	t.Run("headless_SetSystemPreferences_and_attachPlatform_initial_motion_mode", func(t *testing.T) {
		t.Parallel()
		active := NewState(false)
		boxRef := NewRef()
		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			st := NewStyle().Width(60).Height(30).ScaleEffect(1).Transition(200 * time.Millisecond).Ease(Linear)
			if active.Get(cx) {
				st = st.ScaleEffect(2)
			}
			return Div().Ref(boxRef).Style(st.Build())
		}), true)
		hc.Settle()
		assertVerifyClean(t, hc)

		active.Set(true)
		hc.Frame()
		hc.Advance(100 * time.Millisecond)
		assertVerifyClean(t, hc)
		box := resolveNodeByRef(hc, boxRef)
		gotScale, _, _ := nodeVisualEffect(box)
		if !approxFloat32(gotScale, 1.5, 0.06) {
			t.Fatalf("expected ScaleEffect ~1.5 before SetSystemPreferences(ReducedMotion:true), got %v", gotScale)
		}

		hc.SetSystemPreferences(corebridge.SystemPreferencesDTO{ReducedMotion: true})
		if hc.app.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("SetSystemPreferences(ReducedMotion:true) mode = %v, want MotionWithoutMovement", hc.app.motion.mode)
		}
		hc.Frame()
		assertVerifyClean(t, hc)
		gotScale, _, _ = nodeVisualEffect(box)
		if !approxFloat32(gotScale, 2.0, 1e-4) {
			t.Fatalf("SetSystemPreferences(ReducedMotion:true) must snap ScaleEffect to 2.0, got %v", gotScale)
		}

		hc.SetSystemPreferences(corebridge.SystemPreferencesDTO{ReducedMotion: false})
		if hc.app.motion.mode != platform.MotionFull {
			t.Fatalf("SetSystemPreferences(ReducedMotion:false) mode = %v, want MotionFull", hc.app.motion.mode)
		}

		// attachPlatform with initial MotionInstant and platform-native MotionMode(true) == MotionInstant.
		winApp := NewApp()
		defer winApp.closeApp()
		winPlat := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
		}
		winPlat.snap.MotionMode = platform.MotionInstant
		winApp.attachPlatform(winPlat)
		if winApp.motion.mode != platform.MotionInstant {
			t.Fatalf("attachPlatform initial MotionInstant not synced: got %v", winApp.motion.mode)
		}
		winPlat.mu.Lock()
		winPlat.snap.MotionMode = platform.MotionFull
		winPlat.mu.Unlock()
		winPlat.firePrefsWatcher()
		winApp.drainPost()
		if winApp.motion.mode != platform.MotionFull {
			t.Fatalf("expected MotionFull after OS flip, got %v", winApp.motion.mode)
		}
		winApp.SetReducedMotionOverride(true)
		if winApp.motion.mode != platform.MotionInstant {
			t.Fatalf("SetReducedMotionOverride(true) on MotionInstant platform = %v, want MotionInstant", winApp.motion.mode)
		}
	})
}

func TestExternalDropUnder25DEffectAndScrollHitAndLocalPosition(t *testing.T) {
	t.Parallel()
	blue := testRGB(0.1, 0.2, 0.9)
	green := testRGB(0.1, 0.8, 0.2)
	ctrl := NewScrollController()
	dropRef := NewRef()

	var overLocals []Point
	var leaveCount int
	var dropLocal Point
	var droppedText string

	hc := newAnimManualHeadless(t, ScrollView(
		ScrollViewSpec{
			Controller: ctrl,
			Child: Column(
				Div().Style(NewStyle().Width(200).Height(80).Build()),
				Div().Ref(dropRef).
					Style(NewStyle().Width(80).Height(40).MarginLeft(60).
						Background(blue).ScaleEffect(2).
						DragOver(NewStyle().Background(green).Build()).Build()).
					OnExternalDragOver(func(_ *Cx, ev ExternalDropEvent) DropOperation {
						if ev.Leave {
							leaveCount++
							return DropNone
						}
						overLocals = append(overLocals, ev.LocalPosition)
						return DropCopy
					}).
					OnExternalDrop(DataFormatText, func(_ *Cx, ev ExternalDropEvent) bool {
						dropLocal = ev.LocalPosition
						droppedText = ev.Data.Text
						return true
					}),
				Div().Style(NewStyle().Width(200).Height(200).Build()),
			),
		},
	).Style(NewStyle().Width(240).Height(160).Build()), true)
	hc.Settle()
	assertVerifyClean(t, hc)

	hc.win.Run(func(cx *Cx) {
		ctrl.ScrollTo(cx, Point{X: 0, Y: 40}, ScrollOptions{})
	})
	hc.Frame()
	assertVerifyClean(t, hc)

	// Layout box is at X=[60,140], Y=[80,120]; after scrollY=40 visual center is (100, 60).
	// Under 2x ScaleEffect around center (0.5, 0.5), visual rect is X=[20,180], Y=[20,100].
	// Window point (30, 30) lies outside unscaled bounds [60..140, 40..80] (overhang) and maps to
	// local = ((30-100)/2 + 40, (30-60)/2 + 20) = (5, 5).
	op := hc.DragExternalAt(30, 30, uint16(DataFormatText), uint8(DropCopy), true)
	if DropOperation(op) != DropCopy {
		t.Fatalf("DragExternalAt in 2.5D overhang returned %v, want DropCopy", DropOperation(op))
	}
	if len(overLocals) != 1 || !approxFloat32(overLocals[0].X, 5, 0.05) || !approxFloat32(overLocals[0].Y, 5, 0.05) {
		t.Fatalf("OnExternalDragOver 2.5D+scroll LocalPosition = %+v, want (5, 5)", overLocals)
	}
	dropNode := resolveNodeByRef(hc, dropRef)
	if dropNode.flags&flagHasDragOver == 0 {
		t.Fatalf("expected flagHasDragOver set on 2.5D drop target, flags=%#x", dropNode.flags)
	}
	hc.Frame()
	assertVerifyClean(t, hc)
	if !approxFloat32(dropNode.cold.dynStyle.resolved.bg.G, 0.8, 0.02) {
		t.Fatalf("expected .DragOver green background applied, got %+v", dropNode.cold.dynStyle.resolved.bg)
	}

	dropOp := hc.DropExternalAt(30, 30, DataPackage{Text: "hello-25d", hasText: true}, uint8(DropCopy), true)
	if DropOperation(dropOp) != DropCopy {
		t.Fatalf("DropExternalAt in 2.5D overhang returned %v, want DropCopy", DropOperation(dropOp))
	}
	if droppedText != "hello-25d" || !approxFloat32(dropLocal.X, 5, 0.05) || !approxFloat32(dropLocal.Y, 5, 0.05) {
		t.Fatalf("OnExternalDrop got text=%q local=%+v, want hello-25d (5, 5)", droppedText, dropLocal)
	}
	if leaveCount != 1 || dropNode.flags&flagHasDragOver != 0 {
		t.Fatalf("post-drop leave/flag cleanup failed: leaveCount=%d flags=%#x", leaveCount, dropNode.flags)
	}
	hc.Frame()
	assertVerifyClean(t, hc)
	if !approxFloat32(dropNode.cold.dynStyle.resolved.bg.B, 0.9, 0.02) {
		t.Fatalf("expected background restored to blue after drop leave, got %+v", dropNode.cold.dynStyle.resolved.bg)
	}
}

func TestAttachPlatformForcedMotionModeTxIsolation(t *testing.T) {
	t.Parallel()

	t.Run("panic_in_forced_motion_probe_rolls_back_attach", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.SetReducedMotionOverride(true)

		p := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
			onForcedMotion: func() {
				panic("forced-motion-probe-boom")
			},
		}
		p.snap = platform.SystemPreferencesSnapshot{
			Dark:       true,
			MotionMode: platform.MotionInstant,
			TextScale:  1.5,
		}

		panicked := false
		func() {
			defer func() {
				if r := recover(); r == "forced-motion-probe-boom" {
					panicked = true
				} else if r != nil {
					panic(r)
				}
			}()
			app.attachPlatform(p)
		}()
		if !panicked {
			t.Fatal("expected attachPlatform to propagate panic from MotionMode(true)")
		}
		if app.plat != nil {
			t.Fatal("failed attach must roll back app.plat to nil")
		}
		if p.detachPrefs != 1 || p.detachLoc != 1 {
			t.Fatalf("failed attach must detach watchers cleanly: detachPrefs=%d detachLoc=%d", p.detachPrefs, p.detachLoc)
		}
		if sp := app.SystemPreferences(); sp.Appearance != AppearanceLight || sp.TextScale != defaultTextScale {
			t.Fatalf("failed attach must not commit partial prefs: %+v", sp)
		}
		env := app.sysEnv.Load()
		if env == nil || env.sysForcedMotionMode != 0 {
			t.Fatalf("failed attach must keep sysForcedMotionMode=0, got %+v", env)
		}
		if !app.ReducedMotion() || app.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("failed attach must preserve prior override state without tearing: rm=%v mode=%v",
				app.ReducedMotion(), app.motion.mode)
		}
	})

	t.Run("reentrant_attachPlatform_in_forced_motion_probe_aborts_p1_and_commits_p2", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		app.SetReducedMotionOverride(true)

		p2PreCommitChecked := false
		p2 := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
		}
		p2.snap = platform.SystemPreferencesSnapshot{
			Dark:       false,
			MotionMode: platform.MotionFull,
		}
		p2.onWatchPrefs = func(func()) {
			p2PreCommitChecked = true
			if sp := app.storedSystemPreferences(); sp.Appearance != AppearanceLight || sp.ReducedMotion {
				t.Fatalf("p1 prefs committed before p2 attach: %+v", sp)
			}
			if app.motion.mode != platform.MotionWithoutMovement {
				t.Fatalf("p1 motion mode leaked before p2 commit: got %v, want MotionWithoutMovement", app.motion.mode)
			}
			if app.sysEnv.Load().sysForcedMotionMode != 0 {
				t.Fatalf("p1 sysForcedMotionMode leaked before p2 commit: got %v, want 0", app.sysEnv.Load().sysForcedMotionMode)
			}
		}

		p1 := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
		}
		p1.snap = platform.SystemPreferencesSnapshot{
			Dark:       true,
			MotionMode: platform.MotionWithoutMovement,
		}
		p1.onForcedMotion = func() {
			p1.onForcedMotion = nil
			app.attachPlatform(p2)
		}

		app.attachPlatform(p1)
		if !p2PreCommitChecked {
			t.Fatal("expected p2 pre-commit WatchSystemPreferences hook to run")
		}
		if app.plat != p2 {
			t.Fatalf("expected reentrant p2 attached, got %T", app.plat)
		}
		if p1.detachPrefs != 1 || p1.detachLoc != 1 || p2.detachPrefs != 0 {
			t.Fatalf("watcher detach mismatch: p1=(%d,%d) p2=%d", p1.detachPrefs, p1.detachLoc, p2.detachPrefs)
		}
		if sp := app.SystemPreferences(); sp.Appearance != AppearanceLight || sp.ReducedMotion {
			t.Fatalf("p1 prefs leaked across reentrant attach to p2: %+v", sp)
		}
		if app.motion.mode != platform.MotionInstant || app.sysEnv.Load().sysForcedMotionMode != platform.MotionInstant {
			t.Fatalf("p2 forced motion mode not committed: mode=%v cached=%v",
				app.motion.mode, app.sysEnv.Load().sysForcedMotionMode)
		}

		// Detaching platform clears sysForcedMotionMode and immediately converges app.motion.mode
		// back to MotionWithoutMovement without requiring another override toggle.
		app.attachPlatform(nil)
		if app.sysEnv.Load().sysForcedMotionMode != 0 {
			t.Fatalf("attachPlatform(nil) must clear sysForcedMotionMode, got %v", app.sysEnv.Load().sysForcedMotionMode)
		}
		if app.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("attachPlatform(nil) must immediately converge app.motion.mode to MotionWithoutMovement, got %v", app.motion.mode)
		}
	})

	t.Run("non_commit_exits_converge_motion_mode_from_stale_instant", func(t *testing.T) {
		t.Parallel()

		newInstantAttachedApp := func() *App {
			app := NewApp()
			app.SetReducedMotionOverride(true)
			pWin := &motionOverridePlatform{forcedMode: platform.MotionInstant}
			pWin.snap = platform.SystemPreferencesSnapshot{MotionMode: platform.MotionFull}
			app.attachPlatform(pWin)
			if app.motion.mode != platform.MotionInstant {
				t.Fatalf("precondition failed: expected MotionInstant after pWin attach, got %v", app.motion.mode)
			}
			return app
		}

		// 1. attachPlatform(nil) non-commit exit.
		appNil := newInstantAttachedApp()
		defer appNil.closeApp()
		appNil.attachPlatform(nil)
		if appNil.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("attachPlatform(nil) left stale app.motion.mode=%v, want MotionWithoutMovement", appNil.motion.mode)
		}

		// 2. Rebind panic unwind defer exit.
		appPanic := newInstantAttachedApp()
		defer appPanic.closeApp()
		pBad := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
			onForcedMotion: func() {
				panic("rebind-forced-boom")
			},
		}
		panicked := false
		func() {
			defer func() {
				if r := recover(); r == "rebind-forced-boom" {
					panicked = true
				} else if r != nil {
					panic(r)
				}
			}()
			appPanic.attachPlatform(pBad)
		}()
		if !panicked {
			t.Fatal("expected rebind panic to propagate")
		}
		if appPanic.plat != nil || appPanic.sysEnv.Load().sysForcedMotionMode != 0 {
			t.Fatalf("rebind panic failed to clear platform binding: plat=%v cached=%v",
				appPanic.plat, appPanic.sysEnv.Load().sysForcedMotionMode)
		}
		if appPanic.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("rebind panic unwind left stale app.motion.mode=%v, want MotionWithoutMovement", appPanic.motion.mode)
		}

		// 3. cap-16 rebind loop abort normal exit.
		appCap := newInstantAttachedApp()
		defer appCap.closeApp()
		var appErrs []error
		appCap.OnError(func(err error) { appErrs = append(appErrs, err) })
		rebindCount := 0
		var makeLoopPlat func() *motionOverridePlatform
		makeLoopPlat = func() *motionOverridePlatform {
			lp := &motionOverridePlatform{forcedMode: platform.MotionInstant}
			lp.onProbePrefs = func() {
				rebindCount++
				if rebindCount <= maxAttachPlatformRebinds+2 {
					appCap.attachPlatform(makeLoopPlat())
				}
			}
			return lp
		}
		appCap.attachPlatform(makeLoopPlat())
		if appCap.plat != nil || appCap.sysEnv.Load().sysForcedMotionMode != 0 {
			t.Fatalf("cap-16 abort failed to clear platform binding: plat=%v cached=%v",
				appCap.plat, appCap.sysEnv.Load().sysForcedMotionMode)
		}
		if len(appErrs) == 0 {
			t.Fatal("expected cap-16 abort to record app error")
		}
		if appCap.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("cap-16 abort left stale app.motion.mode=%v, want MotionWithoutMovement", appCap.motion.mode)
		}
	})

	t.Run("reentrant_closeApp_in_forced_motion_probe_rolls_back_cleanly", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		app.SetReducedMotionOverride(true)

		p := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
			onForcedMotion: func() {
				app.closeApp()
			},
		}
		p.snap = platform.SystemPreferencesSnapshot{
			Dark:       true,
			MotionMode: platform.MotionInstant,
		}

		app.attachPlatform(p)
		if app.isAlive() || app.plat != nil {
			t.Fatalf("reentrant closeApp must leave app dead and plat nil: alive=%v plat=%v", app.isAlive(), app.plat)
		}
		if p.detachPrefs != 1 || p.detachLoc != 1 {
			t.Fatalf("reentrant closeApp must detach watchers: detachPrefs=%d detachLoc=%d", p.detachPrefs, p.detachLoc)
		}
		if sp := app.storedSystemPreferences(); sp.Appearance != AppearanceLight {
			t.Fatalf("reentrant closeApp must not commit p prefs: %+v", sp)
		}
	})

	t.Run("onPlatformPreferencesChanged_stale_token_during_forced_motion_probe_discards_update", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		p1 := &motionOverridePlatform{
			forcedMode: platform.MotionWithoutMovement,
		}
		p1.snap = platform.SystemPreferencesSnapshot{
			Dark:       false,
			MotionMode: platform.MotionFull,
		}
		p2 := &motionOverridePlatform{
			forcedMode: platform.MotionWithoutMovement,
		}
		p2.snap = platform.SystemPreferencesSnapshot{
			Dark:       false,
			MotionMode: platform.MotionFull,
		}

		app.attachPlatform(p1)
		app.SetReducedMotionOverride(true)

		p1.mu.Lock()
		p1.snap.Dark = true
		p1.snap.MotionMode = platform.MotionInstant
		p1.forcedMode = platform.MotionInstant
		p1.onForcedMotion = func() {
			p1.mu.Lock()
			p1.onForcedMotion = nil
			p1.mu.Unlock()
			app.attachPlatform(p2)
		}
		p1.mu.Unlock()

		p1.firePrefsWatcher()
		app.drainPost()

		if app.plat != p2 {
			t.Fatalf("expected p2 active after rebind during prefs callback, got %T", app.plat)
		}
		if sp := app.SystemPreferences(); sp.Appearance != AppearanceLight || sp.ReducedMotion {
			t.Fatalf("stale p1 preference update was not discarded: %+v", sp)
		}
		if app.motion.mode != platform.MotionWithoutMovement {
			t.Fatalf("stale p1 forcedMotionMode leaked into app.motion.mode: got %v", app.motion.mode)
		}
	})

	t.Run("SetReducedMotionOverride_makes_zero_platform_outbound_calls", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		p := &motionOverridePlatform{
			forcedMode: platform.MotionInstant,
		}
		p.snap = platform.SystemPreferencesSnapshot{MotionMode: platform.MotionFull}
		app.attachPlatform(p)

		p.mu.Lock()
		before := p.forcedProbeCalls
		p.mu.Unlock()

		app.SetReducedMotionOverride(true)
		if app.motion.mode != platform.MotionInstant {
			t.Fatalf("cached forced mode not applied: got %v, want MotionInstant", app.motion.mode)
		}
		app.SetReducedMotionOverride(false)
		app.ClearReducedMotionOverride()
		app.SetReducedMotionOverride(true)

		p.mu.Lock()
		after := p.forcedProbeCalls
		p.mu.Unlock()
		if after != before {
			t.Fatalf("SetReducedMotionOverride/Clear made %d outbound platform MotionMode(true) calls, want 0", after-before)
		}
	})
}

func TestSnapshotToPreferencesOutOfRangeMotionModeNormalized(t *testing.T) {
	t.Parallel()

	if got := readPlatformForcedMotionMode(nil); got != 0 {
		t.Fatalf("readPlatformForcedMotionMode(nil) = %v, want 0", got)
	}
	if got := desiredMotionModeFromEnv(nil); got != platform.MotionFull {
		t.Fatalf("desiredMotionModeFromEnv(nil) = %v, want MotionFull", got)
	}

	snap := platform.SystemPreferencesSnapshot{
		MotionMode: platform.MotionMode(99),
	}
	if prefs := snapshotToPreferences(snap); prefs.ReducedMotion {
		t.Fatalf("snapshotToPreferences(MotionMode(99)).ReducedMotion = true, want false")
	}

	app := NewApp()
	defer app.closeApp()
	p := &motionOverridePlatform{
		forcedMode: platform.MotionInstant,
	}
	p.snap = snap
	app.attachPlatform(p)

	if app.ReducedMotion() || app.SystemPreferences().ReducedMotion || app.motion.mode != platform.MotionFull {
		t.Fatalf("out-of-range MotionMode(99) mismatch: effRM=%v rawRM=%v motionMode=%v",
			app.ReducedMotion(), app.SystemPreferences().ReducedMotion, app.motion.mode)
	}

	// Headless applySystemPreferences must preserve cached platform sysForcedMotionMode.
	app.applySystemPreferences(SystemPreferences{ReducedMotion: true}, false)
	if app.sysEnv.Load().sysForcedMotionMode != platform.MotionInstant {
		t.Fatalf("headless applySystemPreferences overwrote sysForcedMotionMode: got %v, want MotionInstant",
			app.sysEnv.Load().sysForcedMotionMode)
	}
}
