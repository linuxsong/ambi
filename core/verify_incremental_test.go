package core

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// #26: TestOracleSymmetryPreFrameColdCompareAnimAndNilAppCx verifies:
//   - all new verify_incremental.go mismatch branches (6-channel nodeAnimCold, theme shell,
//     overlay transparent-black, presented.{appTheme,prevMap,pendingSync}, 5-slot delayWakes,
//     compareCanvasDelayWakes),
//   - Oracle verification tree writeExternal==false leaves main shared Ref/TextFieldState/
//     ScrollController unpolluted across add/move/unmount,
//   - Oracle replay panic triggers !normalReturn unwind cleanly,
//   - non-ManualClock Headless with VerifyIncremental(true) stays clean,
//   - nilAppCx and non-nil app Cx/paintReadCtx exercise canRecordAnimClock/stillMoving/wakeAt.
func TestOracleSymmetryPreFrameColdCompareAnimAndNilAppCx(t *testing.T) {
	t.Parallel()

	t.Run("mismatch_branches_presented_anim_theme_overlay_and_canvas_delay", func(t *testing.T) {
		t.Parallel()
		t0 := time.Unix(1000, 0)
		// 1. comparePresentedStyleState mismatch branches.
		a := &presentedStyleState{appTheme: LightTheme(), pendingSync: false}
		b := &presentedStyleState{appTheme: LightTheme(), pendingSync: true}
		if comparePresentedStyleState(a, b, nil) == nil {
			t.Fatal("expected pendingSync mismatch")
		}
		b.pendingSync = false
		b.appTheme = DarkTheme()
		if comparePresentedStyleState(a, b, nil) == nil {
			t.Fatal("expected appTheme mismatch")
		}
		b.appTheme = LightTheme()
		a.prevMap = map[NodeID]presentedStylePrev{1: {hasRawText: true, rawText: testRGB(1, 0, 0), theme: LightTheme()}}
		if comparePresentedStyleState(a, b, map[NodeID]NodeID{1: 10}) == nil {
			t.Fatal("expected prevMap len mismatch")
		}
		b.prevMap = map[NodeID]presentedStylePrev{10: {hasRawText: true, rawText: testRGB(0, 1, 0), theme: LightTheme()}}
		if comparePresentedStyleState(a, b, map[NodeID]NodeID{1: 10}) == nil {
			t.Fatal("expected prevMap value mismatch")
		}
		if comparePresentedStyleState(a, b, map[NodeID]NodeID{}) == nil {
			t.Fatal("expected prevMap missing in mainToRef mismatch")
		}
		if comparePresentedStyleState(a, b, map[NodeID]NodeID{1: 99}) == nil {
			t.Fatal("expected prevMap missing in ref mismatch")
		}

		// 2. compareNodeAnimCold mismatch branches.
		na := &nodeAnimCold{}
		nb := &nodeAnimCold{}
		rnA := &RenderNode{cold: &nodeCold{anim: na}}
		rnB := &RenderNode{cold: &nodeCold{anim: nb}}
		rnEmpty := &RenderNode{}
		if compareNodeAnimCold("/n", rnA, rnEmpty) == nil {
			t.Fatal("expected nodeAnimCold presence mismatch")
		}
		na.styleAllMotionVer = 2
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected styleAllMotionVer mismatch")
		}
		na.styleAllMotionVer = 0
		na.channels[animChScale] = animChannel{phase: animMoving, dims: 1, dur: time.Second, start: t0}
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected channel mismatch")
		}
		nb.channels[animChScale] = animChannel{phase: animDelayed, dims: 1, dur: time.Second, start: t0}
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected animPhase mismatch (animMoving vs animDelayed)")
		}
		na.channels[animChScale] = animChannel{}
		nb.channels[animChScale] = animChannel{}
		na.hasTarget = true
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected hasTarget mismatch")
		}
		nb.hasTarget = true
		na.targetHasRawText = true
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected targetHasRawText mismatch")
		}
		nb.targetHasRawText = true
		na.targetRawText = testRGB(0.2, 0.3, 0.4)
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected targetRawText mismatch")
		}
		nb.targetRawText = na.targetRawText
		na.targetOpacity = 0.5
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected targetOpacity mismatch")
		}
		nb.targetOpacity = 0.5
		na.targetResolved.opacity = 0.75
		if compareNodeAnimCold("/n", rnA, rnB) == nil {
			t.Fatal("expected targetResolved mismatch")
		}

		// 3. compareAnimClockState 5-slot + moving sets mismatch branches.
		am := &animClockState{rootReconcile: true}
		ar := &animClockState{rootReconcile: false}
		if compareAnimClockState(am, ar, nil, nil) == nil {
			t.Fatal("expected rootReconcile mismatch")
		}
		ar.rootReconcile = true
		am.rootDelayWake = t0
		if compareAnimClockState(am, ar, nil, nil) == nil {
			t.Fatal("expected rootDelayWake mismatch")
		}
		ar.rootDelayWake = t0
		am.reconcileIDs = map[NodeID]struct{}{1: {}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, nil) == nil {
			t.Fatal("expected reconcileIDs mismatch")
		}
		ar.reconcileIDs = map[NodeID]struct{}{10: {}}
		am.paintIDs = map[NodeID]struct{}{1: {}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, nil) == nil {
			t.Fatal("expected paintIDs mismatch")
		}
		ar.paintIDs = map[NodeID]struct{}{10: {}}
		am.transitionIDs = map[NodeID]struct{}{1: {}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, nil) == nil {
			t.Fatal("expected transitionIDs mismatch")
		}
		ar.transitionIDs = map[NodeID]struct{}{10: {}}
		mSub := &nodeSubscriber{nodeID: 1, kind: subVirtualRow}
		rSub := &nodeSubscriber{nodeID: 10, kind: subVirtualRow}
		am.virtualRowSubs = map[*nodeSubscriber]struct{}{mSub: {}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSub}) == nil {
			t.Fatal("expected virtualRowSubs len mismatch")
		}
		ar.virtualRowSubs = map[*nodeSubscriber]struct{}{rSub: {}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, nil) == nil {
			t.Fatal("expected virtualRowSubs missing in rowSubMap mismatch")
		}
		rSubOther := &nodeSubscriber{nodeID: 11, kind: subVirtualRow}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSubOther}) == nil {
			t.Fatal("expected virtualRowSubs mapped missing in ref mismatch")
		}
		am.virtualRowDelayWakes = map[*nodeSubscriber]time.Time{mSub: t0}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSub}) == nil {
			t.Fatal("expected virtualRowDelayWakes len mismatch")
		}
		ar.virtualRowDelayWakes = map[*nodeSubscriber]time.Time{rSub: t0}
		if compareVirtualRowDelayWakes(am.virtualRowDelayWakes, ar.virtualRowDelayWakes, nil) == nil {
			t.Fatal("expected virtualRowDelayWakes missing in rowSubMap mismatch")
		}
		if compareVirtualRowDelayWakes(am.virtualRowDelayWakes, ar.virtualRowDelayWakes, map[*nodeSubscriber]*nodeSubscriber{mSub: rSubOther}) == nil {
			t.Fatal("expected virtualRowDelayWakes mapped missing in ref mismatch")
		}
		ar.virtualRowDelayWakes = map[*nodeSubscriber]time.Time{rSub: t0.Add(time.Second)}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSub}) == nil {
			t.Fatal("expected virtualRowDelayWakes timestamp mismatch")
		}
		ar.virtualRowDelayWakes = map[*nodeSubscriber]time.Time{rSub: t0}
		am.delayWakes = map[NodeID]delayWakeRec{1: {transitionAt: t0}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSub}) == nil {
			t.Fatal("expected delayWakes mismatch")
		}
		ar.delayWakes = map[NodeID]delayWakeRec{10: {transitionAt: t0}, 20: {paintAt: t0}}
		if compareAnimClockState(am, ar, map[NodeID]NodeID{1: 10}, map[*nodeSubscriber]*nodeSubscriber{mSub: rSub}) == nil {
			t.Fatal("expected delayWakes non-canvas count mismatch")
		}

		// 4. compareCanvasDelayWakes mismatch branches.
		mainDelays := map[NodeID]delayWakeRec{1: {canvasAt: t0}}
		if compareCanvasDelayWakes(mainDelays, map[NodeID]time.Time{}, map[NodeID]NodeID{1: 10}) == nil {
			t.Fatal("expected canvas delay missing in ref")
		}
		if compareCanvasDelayWakes(mainDelays, map[NodeID]time.Time{10: t0.Add(time.Second)}, map[NodeID]NodeID{1: 10}) == nil {
			t.Fatal("expected canvas delay timestamp mismatch")
		}
		if compareCanvasDelayWakes(mainDelays, map[NodeID]time.Time{10: t0}, map[NodeID]NodeID{}) == nil {
			t.Fatal("expected canvas delay missing in mainToRef")
		}
		if compareCanvasDelayWakes(mainDelays, map[NodeID]time.Time{10: t0, 20: t0}, map[NodeID]NodeID{1: 10}) == nil {
			t.Fatal("expected canvas delay len mismatch")
		}
		if err := compareCanvasDelayWakes(mainDelays, map[NodeID]time.Time{10: t0}, map[NodeID]NodeID{1: 10}); err != nil {
			t.Fatalf("matching canvas delay wakes failed: %v", err)
		}

		// 5. compareNodeOverlay presentedTheme mismatch branch.
		ovA := &RenderNode{kind: kindOverlay, cold: &nodeCold{overlay: &overlayCold{presentedTheme: LightTheme()}}}
		ovB := &RenderNode{kind: kindOverlay, cold: &nodeCold{overlay: &overlayCold{presentedTheme: DarkTheme()}}}
		if compareNodeOverlay("/ov", nil, nil, ovA, ovB, nil, nil, nil, false) == nil {
			t.Fatal("expected overlayCold presentedTheme mismatch")
		}
	})

	t.Run("oracle_writeExternal_false_preserves_shared_Ref_TextFieldState_ScrollController", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		sharedRef := NewRef()
		sharedTF := NewTextFieldState("hello")
		sharedScroll := NewScrollController()

		hc := newAnimManualHeadless(t, Func(func(cx *Cx) Element {
			p := phase.Get(cx)
			switch p {
			case 0:
				return Column(
					Div().Ref(sharedRef).Style(NewStyle().Width(40).Height(20).Build()),
					EditableText(EditableTextSpec{State: sharedTF}).Style(NewStyle().Width(60).Height(20).Build()),
					ScrollView(ScrollViewSpec{
						Controller: sharedScroll,
						Child:      Div().Style(NewStyle().Width(60).Height(100).Build()),
					}).Style(NewStyle().Width(60).Height(40).Build()),
				)
			case 1:
				// Move all three into nested wrapper.
				return Div(
					ScrollView(ScrollViewSpec{
						Controller: sharedScroll,
						Child:      Div().Style(NewStyle().Width(60).Height(100).Build()),
					}).Style(NewStyle().Width(60).Height(40).Build()),
					EditableText(EditableTextSpec{State: sharedTF}).Style(NewStyle().Width(60).Height(20).Build()),
					Div().Ref(sharedRef).Style(NewStyle().Width(40).Height(20).Build()),
				)
			default:
				// Unmount all three.
				return Div().Style(NewStyle().Width(40).Height(20).Build())
			}
		}), true, withVerifyIncremental(true))
		hc.Settle()
		assertVerifyClean(t, hc)

		mainTree := hc.liveTree()
		assertSharedOwners := func(expectBound bool) {
			t.Helper()
			if expectBound {
				if sharedRef.ownerTree != mainTree || sharedRef.NodeID() != mainTree.refs[sharedRef] {
					t.Fatalf("Oracle polluted sharedRef: owner=%p want=%p", sharedRef.ownerTree, mainTree)
				}
				if sharedScroll.ownerTree != mainTree || sharedScroll.boundNode != mainTree.scrollControllers[sharedScroll] {
					t.Fatalf("Oracle polluted sharedScroll: owner=%p want=%p", sharedScroll.ownerTree, mainTree)
				}
				if sharedTF.ownerApp != mainTree.app {
					t.Fatalf("Oracle polluted sharedTF.ownerApp: %p want %p", sharedTF.ownerApp, mainTree.app)
				}
			} else {
				if sharedRef.ownerTree != nil || sharedRef.NodeID() != 0 {
					t.Fatalf("unmounted sharedRef still bound: owner=%p id=%d", sharedRef.ownerTree, sharedRef.NodeID())
				}
				if sharedScroll.ownerTree != nil || sharedScroll.boundNode != 0 {
					t.Fatalf("unmounted sharedScroll still bound: owner=%p id=%d", sharedScroll.ownerTree, sharedScroll.boundNode)
				}
			}
		}

		assertSharedOwners(true)
		phase.Set(1)
		hc.Frame()
		assertVerifyClean(t, hc)
		assertSharedOwners(true)

		phase.Set(2)
		hc.Frame()
		assertVerifyClean(t, hc)
		assertSharedOwners(false)
	})

	t.Run("oracle_replay_panic_hits_unwind_and_nilAppCx_guard", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		var rec readRecorder
		nilAppCx := &Cx{readTarget: &rec, now: time.Unix(100, 0)}
		nilAppPaintRC := &paintReadCtx{readTarget: &rec, now: time.Unix(100, 0)}
		liveAppCx := &Cx{app: app, readTarget: &rec, now: time.Unix(100, 0)}
		liveAppPaintRC := &paintReadCtx{app: app, readTarget: &rec, now: time.Unix(100, 0)}

		// Outside VerifyReadOnly: both nilApp and liveApp contexts record anim clock.
		if !nilAppCx.canRecordAnimClock() || !liveAppCx.canRecordAnimClock() || !nilAppPaintRC.canRecordAnimClock() || !liveAppPaintRC.canRecordAnimClock() {
			t.Fatal("expected canRecordAnimClock() == true outside VerifyReadOnly")
		}
		nilAppCx.stillMoving()
		nilAppCx.wakeAt(time.Unix(101, 0))
		if !rec.stillMoving || !rec.delayWakeAt.Equal(time.Unix(101, 0)) {
			t.Fatal("expected nilAppCx outside VerifyReadOnly to record stillMoving/wakeAt")
		}

		// Inside VerifyReadOnly: BOTH app!=nil and nilAppCx/nilAppPaintRC are blocked!
		rec = readRecorder{}
		vrc := &verifyReadContext{app: app, now: time.Unix(100, 0), motionModeVal: platform.MotionFull, hasMotionSnapshot: true}
		app.withVerifyReadOnly(vrc, func() {
			if nilAppCx.canRecordAnimClock() || liveAppCx.canRecordAnimClock() || nilAppPaintRC.canRecordAnimClock() || liveAppPaintRC.canRecordAnimClock() {
				t.Fatal("expected canRecordAnimClock() == false under VerifyReadOnly for non-verify contexts")
			}
			nilAppCx.stillMoving()
			nilAppCx.wakeAt(time.Unix(102, 0))
			nilAppPaintRC.stillMoving()
			nilAppPaintRC.wakeAt(time.Unix(102, 0))
		})
		if rec.stillMoving || !rec.delayWakeAt.IsZero() {
			t.Fatalf("nilAppCx/nilAppPaintRC leaked anim clock writes under VerifyReadOnly: %+v", rec)
		}

		// Oracle replay mismatch panic hits !normalReturn rollback cleanly.
		hc := newAnimManualHeadless(t, Div().Style(NewStyle().Width(40).Height(20).Build()), true, withVerifyIncremental(true))
		hc.Settle()
		pipe := hc.pipeline()
		preTree := clonePreFrameTree(pipe.tree)
		// Corrupt refTree verifyMotionMode so mismatch occurs or inject panic during replay via missing tape.
		badTape := newVerifyBuildTape()
		badTape.canvasDidPaint = true
		err := pipe.verifyFrameAgainstOracleWithScroll(
			Canvas(func(p *Painter) {
				p.FillRect(0, 0, 10, 10, testRGB(1, 0, 0))
			}).Style(NewStyle().Width(40).Height(20).Build()),
			320, 200, 1, pipe.now, pipe.now, preTree, badTape, false, nil,
		)
		if err == nil {
			t.Fatal("expected Oracle mismatch error on missing canvas tape replay")
		}
	})
}
