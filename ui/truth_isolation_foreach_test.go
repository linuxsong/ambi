package ui

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type forEachTruthRowItem struct {
	key  string
	text string
}

type forEachTruthKeyedState struct {
	token int
}

type forEachTruthTrackedComp struct {
	ComponentBase
	id     string
	val    *Value[string]
	builds *int
	seq    int
}

func (c *forEachTruthTrackedComp) Build(cx *Cx) Element {
	*c.builds++
	ks := KeyedState[forEachTruthKeyedState](cx, "ks-"+c.id)
	if ks.token == 0 {
		c.seq++
		ks.token = c.seq
	}
	v := ""
	if c.val != nil {
		v = c.val.Get(cx)
	}
	return Text(fmt.Sprintf("%s:%s:%d", c.id, v, ks.token)).ID("fe-truth-comp-" + c.id)
}

type forEachTruthFaultComp struct {
	ComponentBase
	fail *bool
}

func (c *forEachTruthFaultComp) Build(cx *Cx) Element {
	if *c.fail {
		panic("boom verify")
	}
	return Div().ID("fault-ok").Size(10)
}

func TestForEachTruthConsecutiveFailuresRepaintAndFullRecovery(t *testing.T) {
	t.Run("ProductionRealModelSpliceTwoFailuresRepaintRecover", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		var v0, vNew Value[string]
		v0.Set("v0")
		vNew.Set("new")

		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
			forEachTruthRowItem{key: "r1", text: "one"},
			forEachTruthRowItem{key: "r2", text: "two"},
		)

		rowBuilds := map[string]int{}
		dynBuilds := 0
		memoBuilds := 0
		includeDyn := true
		fail := false
		memoKey := "stable"

		var compR0Builds, compNewBuilds int
		rowTokSeq := 0
		compR0 := &forEachTruthTrackedComp{id: "r0", val: &v0, builds: &compR0Builds}

		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom truth") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		dynHostView := newView(func(cx *Cx) Element {
			if includeDyn {
				return Div().ID("dyn-host").Child(&truthPlainDynComp{id: "plain", builds: &dynBuilds})
			}
			return Div().ID("dyn-host")
		})

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
				Memo(memoKey, func(cx *Cx) Element {
					memoBuilds++
					return Text("memo:" + memoKey).ID("fe-truth-memo")
				}),
				ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
					rowBuilds[it.key]++
					ks := KeyedState[forEachTruthKeyedState](cx, "row-ks")
					if ks.token == 0 {
						rowTokSeq++
						ks.token = rowTokSeq
					}
					if it.key == "r0" {
						return Div().ID("box").Child(compR0, Text(fmt.Sprintf("%s:%d", it.text, ks.token)).ID("lbl"))
					}
					if strings.HasPrefix(it.key, "new") {
						subComp := &forEachTruthTrackedComp{id: it.key, val: &vNew, builds: &compNewBuilds}
						return Div().ID("box").Child(subComp, Text(vNew.Get(cx)).ID("lbl"))
					}
					return Div().ID("box").Child(Text(it.text).ID("lbl"))
				}).ID("fe"),
				Embed(dynHostView),
				Embed(faultView),
			)
		})

		h := headless(t, root)
		noErrors(t, h)
		r0Initial := rowBuilds["r0"]
		compR0Initial := compR0Builds
		if (!h.w.verifyNotify && (r0Initial != 1 || compR0Initial != 1)) || valueSubscriberCount(&v0.source) != 1 {
			t.Fatalf("unexpected initial counts: row=%d comp=%d subs=%d", r0Initial, compR0Initial, valueSubscriberCount(&v0.source))
		}

		// Failure 1: real structural splice (insert new1, remove r1) + faultView Canvas panic.
		// Notice root.dirty stays false and root.output never changes across the failure.
		h.do(func() {
			m.Insert(0, forEachTruthRowItem{key: "new1", text: "n1"})
			m.RemoveByKey("r1")
			fail = true
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure 1")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		// Failure 2 (consecutive, without recovery in between): another splice + panic.
		h.do(func() {
			m.Insert(1, forEachTruthRowItem{key: "new2", text: "n2"})
			fail = true
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure 2")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		// Verify all regenerable caches cleared and output truth kept across double failures.
		var cacheErr string
		h.do(func() {
			for _, s := range h.w.forEaches {
				if s.committedBuilt.build != nil || s.committedBuilt.output == 0 {
					cacheErr = fmt.Sprintf("bad committedBuilt after double failure: %+v", s.committedBuilt)
					return
				}
				for _, row := range s.committedRows {
					if row.committedCache != nil || row.committedBuilt.build != nil || row.committedBuilt.output == 0 {
						cacheErr = fmt.Sprintf("bad row cache after double failure: %+v", row)
						return
					}
				}
				if s.committedByKey["r1"] == nil || s.committedByKey["new1"] != nil || s.committedByKey["new2"] != nil {
					cacheErr = fmt.Sprintf("committed membership corrupted: byKey=%v", s.committedByKey)
					return
				}
			}
			for _, s := range h.w.skipSlots {
				if s.committedComp.build != nil || s.committedComp.output == 0 {
					cacheErr = fmt.Sprintf("bad skipSlot after double failure: %+v", s.committedComp)
					return
				}
			}
		})
		if cacheErr != "" {
			t.Fatal(cacheErr)
		}
		if subs := valueSubscriberCount(&vNew.source); subs != 0 {
			t.Fatalf("stagedAdded rows leaked Value subscription: %d", subs)
		}

		// Real structural splice dirty must set repaintBlocked=true and reject retry credential.
		var blockCheckErr string
		var hoverOff Point
		h.do(func() {
			rootEntry := h.w.views[root]
			var feSlot *forEachSlot
			for _, s := range h.w.forEaches {
				feSlot = s
			}
			if !h.w.repaintBlocked {
				blockCheckErr = "expected repaintBlocked=true after real structural Model splice + failure"
				return
			}
			if feSlot == nil || rootEntry == nil || !rootEntry.comps[feSlot].dirty {
				blockCheckErr = "expected dirty ForEach slot after real structural Model splice + failure"
				return
			}
			if hn := h.w.presented.byID.get("root/hover"); hn != nil {
				hoverOff = Point{X: hn.bounds.X + hn.bounds.Width + 24, Y: hn.bounds.Y + 4}
			}
		})
		if blockCheckErr != "" {
			t.Fatal(blockCheckErr)
		}

		// Independently verify old presented [r0, r1, r2] tree remains repaint-capable via whitebox bypass.
		r0BeforeHover := rowBuilds["r0"]
		h.do(func() { h.w.repaintBlocked = false })
		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		if !h.w.verifyNotify && rowBuilds["r0"] != r0BeforeHover {
			t.Fatalf("whitebox old-tree hover repaint rebuilt ForEach row r0: %d -> %d", r0BeforeHover, rowBuilds["r0"])
		}
		h.do(func() { h.w.repaintBlocked = true })

		// With repaintBlocked restored, natural pointer move out of hover must degrade to full build
		// rather than repainting a stale structural splice.
		h.sendPointer(platform.PointerEvent{Phase: platform.PointerMove, X: hoverOff.X, Y: hoverOff.Y})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected blocked unhover full build to encounter faultView failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()
		var stillBlocked bool
		h.do(func() { stillBlocked = h.w.repaintBlocked })
		if !stillBlocked {
			t.Fatal("expected repaintBlocked=true to stay armed across failed convergence build")
		}

		// Frame 3 recovery: revert pending transient model items and recover cleanly, dropping dynamic comp.
		// Notice root.dirty stayed false -> root e.el reused with unchanged e.output!
		// Note: r0 and r2 kept their original Model rowVersionAt across Reset, whereas r1 was
		// removed in Failure 1 and re-added by Reset (receiving a fresh rowVersionAt).
		r0BeforeRecover := rowBuilds["r0"]
		r2BeforeRecover := rowBuilds["r2"]
		compR0BeforeRecover := compR0Builds
		h.do(func() {
			m.Reset([]forEachTruthRowItem{
				{key: "r0", text: "zero"},
				{key: "r1", text: "one"},
				{key: "r2", text: "two"},
			})
			includeDyn = false
			fail = false
			h.w.invalidate(dynHostView)
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)

		// Unchanged rows (same key & same version) must do 0 row Build re-runs across recovery.
		if !h.w.verifyNotify && (rowBuilds["r0"] != r0BeforeRecover || rowBuilds["r2"] != r2BeforeRecover) {
			t.Fatalf("unchanged rows rebuilt on recovery: r0 %d->%d r2 %d->%d",
				r0BeforeRecover, rowBuilds["r0"],
				r2BeforeRecover, rowBuilds["r2"])
		}
		if !h.w.verifyNotify && compR0Builds != compR0BeforeRecover {
			t.Fatalf("unchanged child comp inside r0 rebuilt on recovery: %d -> %d", compR0BeforeRecover, compR0Builds)
		}
		var dynLeft, newLeft int
		var stillBlockedAfterRecover bool
		h.do(func() {
			dynLeft = len(h.w.dynamicComponents)
			newLeft = len(h.w.newComponents)
			stillBlockedAfterRecover = h.w.repaintBlocked
		})
		if dynLeft != 0 || newLeft != 0 || stillBlockedAfterRecover {
			t.Fatalf("post-recovery leak/block: dyn=%d new=%d repaintBlocked=%v", dynLeft, newLeft, stillBlockedAfterRecover)
		}

		// Row r0's Value subscription & KeyedState must continue to work cleanly.
		r2BeforeV0 := rowBuilds["r2"]
		h.do(func() { v0.Set("v0-updated") })
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "fe-truth-comp-r0").text; got != "r0:v0-updated:1" {
			t.Fatalf("restored row r0 child Value/KeyedState broken: got %q, want r0:v0-updated:1", got)
		}
		if !h.w.verifyNotify && rowBuilds["r2"] != r2BeforeV0 {
			t.Fatalf("v0.Set on r0 rebuilt sibling r2: %d -> %d", r2BeforeV0, rowBuilds["r2"])
		}
	})

	t.Run("VerifyIncrementalNoPendingVersionDoubleFailRepaintRecover", func(t *testing.T) {
		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
			forEachTruthRowItem{key: "r1", text: "one"},
		)
		rowBuilds := map[string]int{}
		fail := false
		includeDyn := true
		dynBuilds := 0

		faultComp := &forEachTruthFaultComp{fail: &fail}
		faultView := newView(func(cx *Cx) Element {
			return Div().ID("fault-wrap").Child(faultComp)
		})
		dynHostView := newView(func(cx *Cx) Element {
			if includeDyn {
				return Div().ID("vdyn-host").Child(&truthPlainDynComp{id: "vdyn", builds: &dynBuilds})
			}
			return Div().ID("vdyn-host")
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) { s.Background(RGB(0xeeeeee)) }),
				Memo("m", func(*Cx) Element { return Text("memo-v").ID("fe-truth-v-memo") }),
				ForEach(m, func(_ *Cx, it forEachTruthRowItem) Element {
					rowBuilds[it.key]++
					return Text(it.text).ID("lbl")
				}).ID("fe"),
				Embed(dynHostView),
				Embed(faultView),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Consecutive failures in verifyIncremental mode with zero pending Model/Value version changes.
		for range 2 {
			h.do(func() {
				fail = true
				h.w.invalidate(faultView)
			})
			h.Settle()
			if len(h.Errors()) == 0 {
				t.Fatal("expected verify-mode panic")
			}
			h.mu.Lock()
			h.errs = nil
			h.mu.Unlock()
		}

		// Under conservative rollback, staging ForEach across second failure marks the committed slot dirty ->
		// repaintBlocked=true until full convergence; Hover while blocked degrades to full build (never
		// tripping verifyIncremental's dirty-ForEach repaint oracle), and natural convergence rebuilds
		// cleanly with 0 rebuilds of unchanged KeyedModel rows.
		var preCheckErr string
		var hoverOff Point
		h.do(func() {
			if !h.w.repaintBlocked {
				preCheckErr = "expected repaintBlocked=true after staged ForEach rollback in second failure"
				return
			}
			if hn := h.w.presented.byID.get("root/hover"); hn != nil {
				hoverOff = Point{X: hn.bounds.X + hn.bounds.Width + 24, Y: hn.bounds.Y + 4}
			}
		})
		if preCheckErr != "" {
			t.Fatal(preCheckErr)
		}

		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		if len(h.Errors()) == 0 {
			t.Fatal("expected blocked hover to degrade to full build and hit faultView panic")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()
		var stillBlocked bool
		h.do(func() { stillBlocked = h.w.repaintBlocked })
		if !stillBlocked {
			t.Fatal("expected repaintBlocked=true to stay armed across failed convergence build")
		}

		r0BeforeRecover := rowBuilds["r0"]
		r1BeforeRecover := rowBuilds["r1"]
		fail = false
		h.do(func() {
			includeDyn = false
			h.w.invalidate(dynHostView)
			if !h.w.hidden {
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: hoverOff.X, Y: hoverOff.Y})
			}
		})
		h.Settle()
		noErrors(t, h)
		var convErr string
		h.do(func() {
			if h.w.presented.repainted || h.w.repaintBlocked {
				convErr = fmt.Sprintf("expected unhover auto-convergence reset block, got repainted=%v blocked=%v",
					h.w.presented.repainted, h.w.repaintBlocked)
			}
		})
		if convErr != "" {
			t.Fatal(convErr)
		}
		if !h.w.verifyNotify && (rowBuilds["r0"] != r0BeforeRecover || rowBuilds["r1"] != r1BeforeRecover) {
			t.Fatalf("verify-mode recovery rebuilt unchanged rows: r0 %d->%d r1 %d->%d",
				r0BeforeRecover, rowBuilds["r0"], r1BeforeRecover, rowBuilds["r1"])
		}
		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
	})
}

func TestForEachTruthRemovedInPass0RevivedInPass1FinalMembershipDiff(t *testing.T) {
	t.Run("Pass0RemovedBAndAddedDThenPass1RevivesB", func(t *testing.T) {
		var vB, vD Value[string]
		vB.Set("B1")
		vD.Set("D1")

		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "A", text: "a"},
			forEachTruthRowItem{key: "B", text: "b"},
			forEachTruthRowItem{key: "C", text: "c"},
		)
		var bBuilds, dBuilds int
		compB := &forEachTruthTrackedComp{id: "B", val: &vB, builds: &bBuilds}
		compD := &forEachTruthTrackedComp{id: "D", val: &vD, builds: &dBuilds}

		side := float32(10)
		armed := false
		var root *viewFunc
		rowTokSeq := 0
		root = newView(func(cx *Cx) Element {
			watch := Div().ID("watch").Size(side).OnSizeChange(func(cx *Cx, _ Size) {
				if armed {
					armed = false
					// Pass 0 removed B (into stagedRemoved) & added D (into stagedAdded).
					// Revive B and remove D in Pass 1 via reportSizes.
					m.RemoveByKey("D")
					m.Insert(1, forEachTruthRowItem{key: "B", text: "b"})
					cx.Notify()
				}
			})
			return Div().ID("root").Column().Child(
				watch,
				ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
					ks := KeyedState[forEachTruthKeyedState](cx, "row-ks")
					if ks.token == 0 {
						rowTokSeq++
						ks.token = rowTokSeq
					}
					switch it.key {
					case "B":
						return Div().ID("box").Child(compB, Text(fmt.Sprintf("B:%d", ks.token)).ID("lbl"))
					case "D":
						return Div().ID("box").Child(compD, Text(vD.Get(cx)).ID("lbl"))
					default:
						return Text(it.text).ID("lbl")
					}
				}).ID("fe"),
			)
		})

		h := headless(t, root)
		noErrors(t, h)
		// Frame 0 initial layout changes watch size (0x0 -> 10x10), firing afterHandler(root)
		// and causing Pass 1 to re-render root (which advances root.output -> ForEach rebuilds compB once per pass).
		if valueSubscriberCount(&vB.source) != 1 || (!h.w.verifyNotify && bBuilds != 2) {
			t.Fatalf("initial B state: subs=%d builds=%d (want subs=1, builds=2)", valueSubscriberCount(&vB.source), bBuilds)
		}

		// Trigger Pass 0 with B deleted & D added while watch resizes -> Pass 1 restores B & drops D.
		h.do(func() {
			m.RemoveByKey("B")
			m.Insert(1, forEachTruthRowItem{key: "D", text: "d"})
			side = 25
			armed = true
			h.w.invalidate(root)
		})
		h.Settle()
		noErrors(t, h)

		// B must survive commitForEaches final membership diff without releasing its sub or KeyedState.
		if subsB := valueSubscriberCount(&vB.source); subsB != 1 {
			t.Fatalf("revived row B lost Value subscription: subs=%d", subsB)
		}
		// D was added in Pass 0 and absent in winning Pass 1: must be cleanly reclaimed via stagedAdded.
		if subsD := valueSubscriberCount(&vD.source); subsD != 0 {
			t.Fatalf("dropped Pass 0 row D leaked Value subscription: subs=%d", subsD)
		}
		h.do(func() {
			for k := range h.w.keyed {
				if strings.Contains(k.id, "/D/") {
					t.Errorf("dropped Pass 0 row D leaked KeyedState: %+v", k)
				}
			}
			vB.Set("B2")
		})
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "fe-truth-comp-B").text; got != "B:B2:1" {
			t.Fatalf("revived row B did not update after vB.Set: got %q, want B:B2:1", got)
		}
	})

	t.Run("SavedBuiltFirstOverwriteLockAcrossMultiPassFailure", func(t *testing.T) {
		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "A", text: "a"},
		)
		step := 0
		fail := false
		side := float32(10)
		var root *viewFunc
		root = newView(func(cx *Cx) Element {
			watch := Div().ID("watch").Size(side).OnSizeChange(func(cx *Cx, _ Size) {
				if step == 1 {
					step = 2
					cx.w.invalidate(root)
				}
			})
			col := Div().ID("root").Column().Child(
				watch,
				ForEach(m, func(_ *Cx, it forEachTruthRowItem) Element {
					return Text(fmt.Sprintf("%s:%d", it.text, step)).ID("lbl")
				}).ID("fe"),
			)
			if fail {
				col.Child(Canvas(func(*Painter) { panic("fail after multi-pass ForEach") }).Size(10))
			}
			return col
		})

		h := headless(t, root)
		noErrors(t, h)

		var committedBuiltBefore builtComponent
		h.do(func() {
			for _, s := range h.w.forEaches {
				committedBuiltBefore = s.committedBuilt
			}
		})

		// Pass 0 and Pass 1 both run buildForEachChild (mutating e.comps[s] twice), then Pass 1 panics.
		update(h, root, func() {
			step = 1
			side = 30
			fail = true
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		var restoredBuilt builtComponent
		h.do(func() {
			for _, s := range h.w.forEaches {
				restoredBuilt = h.w.views[root].comps[s]
			}
		})
		if restoredBuilt.output != committedBuiltBefore.output || restoredBuilt.parentOutput != committedBuiltBefore.parentOutput {
			t.Fatalf("savedBuilt overwritten on Pass 1: got output=%d parent=%d, want output=%d parent=%d",
				restoredBuilt.output, restoredBuilt.parentOutput,
				committedBuiltBefore.output, committedBuiltBefore.parentOutput)
		}
	})
}

func TestForEachTruthWithThemeAndOuterOutputClosureSwapDetection(t *testing.T) {
	t.Run("WithThemeLocalCallbackRerunTriggersClosureSwapAfterReset", func(t *testing.T) {
		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
			forEachTruthRowItem{key: "r1", text: "one"},
		)
		dark := DarkTheme()
		captureVer := 1
		fail := false
		rowBuilds := map[string]int{}

		// Without Value reads inside WithTheme closure or root invalidation, Frame 2 rebuilding
		// root e.el after faultView failure keeps root e.output unchanged while localCallbackGen detects closure swap.
		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom themed") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		root := newView(func(cx *Cx) Element {
			themed := WithTheme(dark, func(*Cx) Element {
				ver := captureVer
				return Div().ID("box").Child(
					ForEach(m, func(_ *Cx, it forEachTruthRowItem) Element {
						rowBuilds[it.key]++
						return Text(fmt.Sprintf("%s:v%d", it.text, ver)).ID("lbl")
					}).ID("fe"),
				)
			})
			return Div().ID("root").Column().Child(themed, Embed(faultView))
		})

		h := headless(t, root)
		noErrors(t, h)
		if got := truthFindNode(h, "lbl").text; got != "zero:v1" {
			t.Fatalf("initial text = %q, want zero:v1", got)
		}
		var rootOut0 uint64
		h.do(func() { rootOut0 = h.w.views[root].output })

		// Clean Model.Insert WITHOUT outer WithTheme re-run must keep r0 builds at 0.
		r0BeforeInsert := rowBuilds["r0"]
		h.do(func() { m.Insert(2, forEachTruthRowItem{key: "r2", text: "two"}) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && rowBuilds["r0"] != r0BeforeInsert {
			t.Fatalf("Model.Insert inside WithTheme rebuilt untouched r0: %d -> %d", r0BeforeInsert, rowBuilds["r0"])
		}

		// Abort via faultView WITHOUT dirtying root (root output stays rootOut0), bump captureVer,
		// then recover via faultView: rebuilding root's cleared e.build re-runs WithTheme closure,
		// so effective localCallbackGen detects the swap and updates to v2.
		h.do(func() {
			fail = true
			captureVer = 2
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		h.do(func() {
			if got := h.w.views[root].output; got != rootOut0 {
				t.Fatalf("root output changed on faultView abort: %d -> %d", rootOut0, got)
			}
			fail = false
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)
		h.do(func() {
			if got := h.w.views[root].output; got != rootOut0 {
				t.Fatalf("root output changed across faultView recovery: %d -> %d", rootOut0, got)
			}
		})
		if got := truthFindNode(h, "lbl").text; got != "zero:v2" {
			t.Fatalf("WithTheme closure swap after failure kept stale row: %q, want zero:v2", got)
		}
	})

	t.Run("PreAttemptRowValueDirtyPreservedAcrossFailureWhileCleanSiblingUnrebuilt", func(t *testing.T) {
		var rowVal Value[string]
		rowVal.Set("before")
		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
			forEachTruthRowItem{key: "r1", text: "one"},
		)
		rowBuilds := map[string]int{}
		fail := false

		listView := newView(func(cx *Cx) Element {
			return Div().ID("list-col").Column().Child(
				ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
					rowBuilds[it.key]++
					if it.key == "r0" {
						return Text("r0:" + rowVal.Get(cx)).ID("lbl-r0")
					}
					return Text(it.text).ID("lbl-r1")
				}).ID("fe"),
			)
		})
		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("fail after pre-attempt row dirty") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Embed(listView),
				Embed(faultView),
			)
		})

		h := headless(t, root)
		noErrors(t, h)

		// Dirty r0 BEFORE Frame 1, then cause Frame 1 to fail via sibling faultView Canvas panic
		// while leaving listView un-dirty so its e.output stays unchanged across recovery.
		h.do(func() {
			rowVal.Set("after")
			fail = true
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected Frame 1 failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		r1BeforeRecover := rowBuilds["r1"]
		h.do(func() {
			fail = false
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)

		if got := truthFindNode(h, "lbl-r0").text; got != "r0:after" {
			t.Fatalf("pre-attempt dirty row r0 lost update across failure: %q, want r0:after", got)
		}
		if !h.w.verifyNotify && rowBuilds["r1"] != r1BeforeRecover {
			t.Fatalf("clean sibling row r1 rebuilt unexpectedly: %d -> %d", r1BeforeRecover, rowBuilds["r1"])
		}
	})
}

type forEachTruthValueComp struct {
	ver        *Value[int]
	captured   *int
	m          *Model[forEachTruthRowItem]
	rowCounter *int
}

func (forEachTruthValueComp) isElement() {}
func (forEachTruthValueComp) component() {}

func (c forEachTruthValueComp) Build(cx *Cx) Element {
	v := c.ver.Get(cx)
	capV := *c.captured
	return Div().ID("val-comp-box").Child(
		ForEach(c.m, func(_ *Cx, it forEachTruthRowItem) Element {
			*c.rowCounter++
			return Text(fmt.Sprintf("%s:v%d:c%d", it.text, v, capV)).ID("vc-lbl")
		}).ID("fe"),
	)
}

func TestForEachClosureDetectionUnderNonPointerComponentAndGridView(t *testing.T) {
	t.Run("NonPointerValueComponentWithForEach", func(t *testing.T) {
		var ver Value[int]
		ver.Set(1)
		captured := 1
		fail := false
		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
		)
		rootRenders := 0
		rowBuilds := 0

		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom val comp") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		root := newView(func(cx *Cx) Element {
			rootRenders++
			return Div().ID("root").Column().Child(
				forEachTruthValueComp{ver: &ver, captured: &captured, m: m, rowCounter: &rowBuilds},
				Embed(faultView),
			)
		})

		h := headless(t, root)
		noErrors(t, h)
		if got := truthFindNode(h, "vc-lbl").text; got != "zero:v1:c1" {
			t.Fatalf("initial text = %q, want zero:v1:c1", got)
		}
		var rootOut0 uint64
		h.do(func() { rootOut0 = h.w.views[root].output })
		renders0 := rootRenders

		// Abort via faultView (clears root's build cache while keeping root e.output == rootOut0),
		// update captured & Value, then recover without invalidating root:
		// non-pointer component re-runs Build -> pushes new localCallbackGen -> ForEach updates row!
		h.do(func() {
			fail = true
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected faultView failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		h.do(func() {
			fail = false
			captured = 2
			ver.Set(2)
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)

		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("root View re-rendered unexpectedly: %d -> %d", renders0, rootRenders)
		}
		h.do(func() {
			if got := h.w.views[root].output; got != rootOut0 {
				t.Fatalf("root output changed: %d -> %d", rootOut0, got)
			}
		})
		if got := truthFindNode(h, "vc-lbl").text; got != "zero:v2:c2" {
			t.Fatalf("non-pointer component ForEach kept stale closure: got %q, want zero:v2:c2", got)
		}
	})

	t.Run("GridViewCellWithForEach", func(t *testing.T) {
		gridItems := NewModel(func(s string) string { return s }, "c0")
		innerModel := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "i0", text: "item"},
		)
		cellCapture := 1
		fail := false
		rootRenders := 0

		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom grid") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		root := newView(func(cx *Cx) Element {
			rootRenders++
			return Div().ID("root").Column().Child(
				GridView("grid", gridItems, func(_ *Cx, _ string, _ int) Element {
					capV := cellCapture
					return Div().ID("cell").Child(
						ForEach(innerModel, func(_ *Cx, it forEachTruthRowItem) Element {
							return Text(fmt.Sprintf("%s:%d", it.text, capV)).ID("gc-lbl")
						}).ID("fe"),
					)
				}).Height(100).CellSize(160, 60),
				Embed(faultView),
			)
		})

		h := headless(t, root)
		noErrors(t, h)
		if got := truthFindNode(h, "gc-lbl").text; got != "item:1" {
			t.Fatalf("initial grid cell ForEach text = %q, want item:1", got)
		}
		var rootOut0 uint64
		h.do(func() { rootOut0 = h.w.views[root].output })
		renders0 := rootRenders

		// Abort via faultView so root build cache clears while root e.el & e.output stay unchanged,
		// advance cellCapture, then recover: gridRow re-runs cell callback -> localCallbackGen detects change.
		h.do(func() {
			fail = true
			h.w.invalidate(faultView)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected faultView failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		h.do(func() {
			fail = false
			cellCapture = 2
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)

		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("root View re-rendered unexpectedly: %d -> %d", renders0, rootRenders)
		}
		h.do(func() {
			if got := h.w.views[root].output; got != rootOut0 {
				t.Fatalf("root output changed: %d -> %d", rootOut0, got)
			}
		})
		if got := truthFindNode(h, "gc-lbl").text; got != "item:2" {
			t.Fatalf("GridView cell ForEach kept stale closure: got %q, want item:2", got)
		}
	})
}

func TestForEachCustomNotifierRemoveThenSameKeyInsertRebuildsAndVerifies(t *testing.T) {
	cm := &customTestModel{items: []customRingItem{
		{id: "r0", text: "old"},
		{id: "r1", text: "stay"},
	}}
	fail := false
	builds := map[string]int{}
	faultComp := &forEachTruthFaultComp{fail: &fail}
	faultView := newView(func(cx *Cx) Element {
		return Div().ID("fault-wrap").Child(faultComp)
	})
	listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
		return Div().ID("list-col").Column().Child(
			ForEach[customRingItem](cm, func(_ *Cx, it customRingItem) Element {
				builds[it.id]++
				return Text(it.text).ID("lbl")
			}).ID("fe"),
		)
	})}
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(listView), Embed(faultView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1. Same-frame Remove(0, 1) + Insert(0, 1) with same key "r0" via splice path.
	stayBefore := builds["r1"]
	h.do(func() {
		cm.items[0] = customRingItem{id: "r0", text: "new-same-frame"}
		cm.NotifyRemoved(0, 1)
		cm.NotifyInserted(0, 1)
	})
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "new-same-frame" {
		t.Fatalf("same-frame remove+reinsert kept stale text: %q, want new-same-frame", got)
	}
	if !h.w.verifyNotify && builds["r1"] != stayBefore {
		t.Fatalf("surviving row r1 rebuilt on r0 remove+insert: %d -> %d", stayBefore, builds["r1"])
	}

	// 2. After a failed frame clears build caches (forcing buildForEachChild instead of splice path),
	// Remove(0, 1) + Insert(0, 1) with same key "r0" still rebuilds r0 while sparing r1.
	h.do(func() {
		fail = true
		h.w.invalidate(faultView)
	})
	h.Settle()
	if len(h.Errors()) == 0 {
		t.Fatal("expected faultView failure")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	stayBeforePostFail := builds["r1"]
	h.do(func() {
		fail = false
		cm.items[0] = customRingItem{id: "r0", text: "new-after-fail"}
		cm.NotifyRemoved(0, 1)
		cm.NotifyInserted(0, 1)
		h.w.invalidate(faultView)
	})
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "new-after-fail" {
		t.Fatalf("post-failure buildForEachChild remove+reinsert kept stale text: %q, want new-after-fail", got)
	}
	if !h.w.verifyNotify && builds["r1"] != stayBeforePostFail {
		t.Fatalf("surviving row r1 rebuilt on post-failure remove+insert: %d -> %d", stayBeforePostFail, builds["r1"])
	}

	// 3. NotifyReset() replaces content of same key "r0" -> unprovable continuity rebuilds it cleanly.
	h.do(func() {
		cm.items[0] = customRingItem{id: "r0", text: "after-reset"}
		cm.NotifyReset()
	})
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "after-reset" {
		t.Fatalf("NotifyReset with same key kept stale text: %q, want after-reset", got)
	}
}

type forEachTruthStaticComp struct {
	ComponentBase
	id     string
	val    *Value[string]
	suffix string
}

func (c *forEachTruthStaticComp) Build(cx *Cx) Element {
	v := c.val.Get(cx)
	return Text(c.id + ":" + v + c.suffix).ID("st-" + c.id)
}

func TestForEachRollbackRetiresCandidateChildGroupAndLinearBatchUndo(t *testing.T) {
	t.Run("FailureRecoveryLoopDoesNotLeakComponentChildrenOrComps", func(t *testing.T) {
		var rowVer Value[int]
		var vKeep, vDead Value[string]
		rowVer.Set(1)
		vKeep.Set("k1")
		vDead.Set("dead")

		m := NewModel(func(it forEachTruthRowItem) string { return it.key },
			forEachTruthRowItem{key: "r0", text: "zero"},
		)
		keepBuilds := 0
		keepComp := &forEachTruthTrackedComp{id: "keep", val: &vKeep, builds: &keepBuilds}
		attachDead := false
		fail := false
		var deadComp *forEachTruthTrackedComp

		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
					ver := rowVer.Get(cx)
					row := Div().ID("row").Child(
						keepComp,
						Text(fmt.Sprintf("%s:%d", it.text, ver)).ID("lbl"),
					)
					if attachDead && deadComp != nil {
						row.Child(deadComp)
					}
					return row
				}).ID("fe"),
			)
			if fail {
				col.Child(Canvas(func(*Painter) { panic("boom leak loop") }).Size(10))
			}
			return col
		})

		h := headless(t, root)
		noErrors(t, h)

		var baselineComps int
		h.do(func() {
			baselineComps = len(h.w.views[root].comps)
		})

		// Repeated fail -> recover loop attaching transient pointer child components inside row "r1".
		for iter := range 4 {
			deadBuilds := 0
			deadComp = &forEachTruthTrackedComp{id: fmt.Sprintf("dead-%d", iter), val: &vDead, builds: &deadBuilds}
			update(h, root, func() {
				rowVer.Set(iter + 2)
				attachDead = true
				fail = true
			})
			if len(h.Errors()) == 0 {
				t.Fatalf("iter %d: expected panic", iter)
			}
			h.mu.Lock()
			h.errs = nil
			h.mu.Unlock()

			// Immediately after rollback, discarded candidate output groups and deadComp must not remain in componentChildren[root].
			var childLeakErr string
			h.do(func() {
				e := h.w.views[root]
				liveOut := make(map[uint64]bool)
				for _, r := range e.comps {
					if r.output != 0 {
						liveOut[r.output] = true
					}
					if r.parentOutput != 0 {
						liveOut[r.parentOutput] = true
					}
				}
				liveOut[e.output] = true
				for out, grp := range h.w.componentChildren[e] {
					if _, deadInGrp := grp[deadComp]; deadInGrp {
						childLeakErr = fmt.Sprintf("iter %d: deadComp leaked into componentChildren output %d", iter, out)
						return
					}
					if !liveOut[out] && len(grp) != 0 {
						childLeakErr = fmt.Sprintf("iter %d: componentChildren retained dropped candidate output %d: %v", iter, out, grp)
						return
					}
				}
			})
			if childLeakErr != "" {
				t.Fatal(childLeakErr)
			}

			// Recover cleanly without deadComp.
			update(h, root, func() {
				attachDead = false
				fail = false
			})
			noErrors(t, h)

			var recoverErr string
			h.do(func() {
				e := h.w.views[root]
				if len(e.comps) != baselineComps {
					recoverErr = fmt.Sprintf("iter %d: e.comps leaked (%d != baseline %d)", iter, len(e.comps), baselineComps)
					return
				}
				if _, leaked := e.comps[deadComp]; leaked {
					recoverErr = fmt.Sprintf("iter %d: deadComp remained in e.comps", iter)
					return
				}
				if len(h.w.retiredChildren) != 0 {
					recoverErr = fmt.Sprintf("iter %d: retiredChildren not drained on commit: %d", iter, len(h.w.retiredChildren))
					return
				}
			})
			if recoverErr != "" {
				t.Fatal(recoverErr)
			}
			if subs := valueSubscriberCount(&vDead.source); subs != 0 {
				t.Fatalf("iter %d: deadComp leaked Value subscription: %d", iter, subs)
			}
		}

		// Committed keepComp remains live and reactive.
		h.do(func() { vKeep.Set("k2") })
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "fe-truth-comp-keep").text; got != "keep:k2:1" {
			t.Fatalf("keepComp lost subscription after loop: got %q", got)
		}
	})

	t.Run("LargeBatchRollbackRestoresAllRowsWithoutQuadraticScan", func(t *testing.T) {
		const nRows = 1000
		items := make([]forEachTruthRowItem, nRows)
		for i := range nRows {
			items[i] = forEachTruthRowItem{key: fmt.Sprintf("k%04d", i), text: "row"}
		}
		m := NewModel(func(it forEachTruthRowItem) string { return it.key }, items...)
		var rowVal, childVal Value[string]
		var failVal Value[bool]
		rowVal.Set("v0")
		childVal.Set("c0")
		failVal.Set(false)

		children := make([]*forEachTruthStaticComp, nRows)
		for i := range nRows {
			children[i] = &forEachTruthStaticComp{id: items[i].key, val: &childVal}
		}

		faultView := newView(func(cx *Cx) Element {
			if failVal.Get(cx) {
				return Canvas(func(*Painter) { panic("boom 1000 rows") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Embed(faultView),
				ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
					idx := 0
					fmt.Sscanf(it.key, "k%04d", &idx)
					return Div().ID("box").Child(
						children[idx],
						Text(rowVal.Get(cx)).ID("lbl"),
					)
				}).ID("fe"),
			)
		})

		h := headless(t, root)
		noErrors(t, h)

		// Rebuild all 1000 rows via forEachRowUpdates (retiring 1000 committed groups into retiredChildren
		// while staging 1000 candidate groups), then fail in sibling faultView so root keeps its cache and undo runs O(N).
		h.do(func() {
			rowVal.Set("v1")
			failVal.Set(true)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		var batchErr string
		h.do(func() {
			e := h.w.views[root]
			committedOut := map[uint64]bool{e.output: true}
			for _, s := range h.w.forEaches {
				if s.committedBuilt.output != 0 {
					committedOut[s.committedBuilt.output] = true
				}
				if s.committedBuilt.parentOutput != 0 {
					committedOut[s.committedBuilt.parentOutput] = true
				}
				for _, row := range s.committedRows {
					if row.committedBuilt.output != 0 {
						committedOut[row.committedBuilt.output] = true
					}
					if row.committedBuilt.parentOutput != 0 {
						committedOut[row.committedBuilt.parentOutput] = true
					}
					grp := h.w.componentChildren[e][row.committedBuilt.output]
					if len(grp) == 0 {
						batchErr = fmt.Sprintf("row %s lost restored componentChildren group", row.key)
						return
					}
				}
			}
			for out, grp := range h.w.componentChildren[e] {
				if !committedOut[out] && len(grp) != 0 {
					batchErr = fmt.Sprintf("componentChildren retained dropped candidate group %d: %v", out, grp)
					return
				}
			}
			for _, rc := range h.w.retiredChildren {
				if committedOut[rc.output] {
					batchErr = fmt.Sprintf("committed group %d remained retired after batch undo", rc.output)
					return
				}
			}
		})
		if batchErr != "" {
			t.Fatal(batchErr)
		}
		if subs := valueSubscriberCount(&childVal.source); subs != nRows {
			t.Fatalf("childVal subscriber count after rollback = %d, want %d", subs, nRows)
		}

		// Clean commit drains the retired discarded candidate groups and keeps all 1000 child components reactive.
		h.do(func() {
			failVal.Set(false)
			childVal.Set("c1")
		})
		h.Settle()
		noErrors(t, h)
		var drainedErr string
		h.do(func() {
			if len(h.w.retiredChildren) != 0 {
				drainedErr = fmt.Sprintf("retiredChildren not drained after recovery commit: len=%d", len(h.w.retiredChildren))
			}
		})
		if drainedErr != "" {
			t.Fatal(drainedErr)
		}
		if subs := valueSubscriberCount(&childVal.source); subs != nRows {
			t.Fatalf("childVal subscriber count after recovery = %d, want %d", subs, nRows)
		}
		if got := truthFindNode(h, "root/fe/k0000/box/st-k0000").text; got != "k0000:c1" {
			t.Fatalf("first row child lost reactivity after 1000-row batch undo: %q", got)
		}
	})
}

type forEachTruthHostComp struct {
	ComponentBase
	hostVer *Value[int]
	memoVer *Value[int]
	rowVal  *Value[string]
	model   *Model[forEachTruthRowItem]
	builds  *int
}

func (c *forEachTruthHostComp) Build(cx *Cx) Element {
	*c.builds++
	hv := c.hostVer.Get(cx)
	return Div().ID("host-box").Column().Child(
		Text(fmt.Sprintf("host:%d", hv)).ID("host-txt"),
		Memo(hv, func(cx *Cx) Element {
			return Text(fmt.Sprintf("hm:%d:%d", hv, c.memoVer.Get(cx))).ID("hm-txt")
		}),
		ForEach(c.model, func(cx *Cx, it forEachTruthRowItem) Element {
			return Text(fmt.Sprintf("%s:%d:%s", it.key, hv, c.rowVal.Get(cx))).ID("fe-txt")
		}).ID("host-fe"),
	)
}

func TestNestedHostForEachAndSkipRollbackDoesNotResurrectRetiredParentGroup(t *testing.T) {
	var hostVer, memoVer Value[int]
	var rowVal Value[string]
	var failVal Value[bool]
	hostVer.Set(1)
	memoVer.Set(10)
	rowVal.Set("v1")
	failVal.Set(false)

	m := NewModel(func(it forEachTruthRowItem) string { return it.key }, forEachTruthRowItem{key: "r0", text: "zero"})
	hostBuilds := 0
	host := &forEachTruthHostComp{
		hostVer: &hostVer,
		memoVer: &memoVer,
		rowVal:  &rowVal,
		model:   m,
		builds:  &hostBuilds,
	}
	rootRenders := 0
	panicCanvasRuns := 0
	var root View
	var candHostOut uint64
	var sawStagedMemo, sawStagedForEach bool
	faultView := newView(func(cx *Cx) Element {
		if failVal.Get(cx) {
			return Canvas(func(*Painter) {
				if !cx.w.verifying() {
					panicCanvasRuns++
					if e := cx.w.views[root]; e != nil {
						candHostOut = e.comps[host].output
					}
					sawStagedMemo = false
					for _, ss := range cx.w.stagedSkips {
						if ss.stagedRebuilt {
							sawStagedMemo = true
							break
						}
					}
					sawStagedForEach = false
					for _, fe := range cx.w.stagedForEaches {
						if fe.stagedRebuilt {
							sawStagedForEach = true
							break
						}
					}
				}
				panic("boom nested host rollback")
			}).Size(10)
		}
		return Div().ID("fault-ok").Size(10)
	})
	root = newView(func(cx *Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(host, Embed(faultView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	renders0 := rootRenders

	const wantPanicErr = "ui: panic while building frame: boom nested host rollback"
	checkRolledBackState := func(label string, e *viewEntry, retiredOut uint64, candOuts []uint64) string {
		if !h.w.verifyNotify && rootRenders != renders0 {
			return fmt.Sprintf("%s: root View unexpectedly re-rendered (%d -> %d)", label, renders0, rootRenders)
		}
		if hr := e.comps[host]; !hr.dirty || hr.build != nil {
			return fmt.Sprintf("%s: host component cache not dirty/reset on rollback: %+v", label, hr)
		}
		if len(h.w.retiredChildren) != 0 {
			return fmt.Sprintf("%s: rollback left uncommitted entries in retiredChildren: %v", label, h.w.retiredChildren)
		}
		if grp := h.w.componentChildren[e][retiredOut]; len(grp) == 0 {
			return fmt.Sprintf("%s: rollback dropped committed host group %d from componentChildren", label, retiredOut)
		}
		for _, candOut := range candOuts {
			if grp := h.w.componentChildren[e][candOut]; len(grp) != 0 {
				return fmt.Sprintf("%s: candidate host group %d retained children after rollback: %v", label, candOut, grp)
			}
		}
		if valueSubscriberCount(&memoVer.source) != 1 || valueSubscriberCount(&rowVal.source) != 1 || valueSubscriberCount(&hostVer.source) != 1 {
			return fmt.Sprintf("%s: lost value subscription after rollback (host=%d memo=%d row=%d)",
				label, valueSubscriberCount(&hostVer.source), valueSubscriberCount(&memoVer.source), valueSubscriberCount(&rowVal.source))
		}
		return ""
	}

	// Repeatedly trigger Host rebuild (retiring H_k -> H_{k+1}) without re-rendering root,
	// forcing nested ForEach & Skip to restore against retired H_k before sibling panic + recovery.
	for iter := range 4 {
		var retiredHostOut uint64
		candHostOut = 0
		sawStagedMemo = false
		sawStagedForEach = false
		runsBefore := panicCanvasRuns
		h.do(func() {
			e := h.w.views[root]
			retiredHostOut = e.comps[host].output
			hostVer.Set(iter + 2)
			failVal.Set(true)
		})
		h.Settle()
		errs := h.Errors()
		if len(errs) != 1 || errs[0].Error() != wantPanicErr {
			t.Fatalf("iter %d: expected exact error %q, got %v", iter, wantPanicErr, errs)
		}
		for _, err := range errs {
			if strings.Contains(err.Error(), "Memo") {
				t.Fatalf("iter %d: unexpected Memo verification error: %v", iter, err)
			}
		}
		if panicCanvasRuns != runsBefore+1 {
			t.Fatalf("iter %d: panicCanvasRuns = %d, want %d", iter, panicCanvasRuns, runsBefore+1)
		}
		if candHostOut == 0 || candHostOut == retiredHostOut {
			t.Fatalf("iter %d: expected candidate Host output to advance (%d -> %d)", iter, retiredHostOut, candHostOut)
		}
		if !sawStagedMemo || !sawStagedForEach {
			t.Fatalf("iter %d: expected Memo & ForEach staged before panic (memo=%v, fe=%v)", iter, sawStagedMemo, sawStagedForEach)
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		var leakErr string
		h.do(func() {
			leakErr = checkRolledBackState(fmt.Sprintf("iter %d", iter), h.w.views[root], retiredHostOut, []uint64{candHostOut})
		})
		if leakErr != "" {
			t.Fatal(leakErr)
		}

		wantMemo := 20 + iter
		wantRow := fmt.Sprintf("v%d", iter+2)
		h.do(func() {
			failVal.Set(false)
			memoVer.Set(wantMemo)
			rowVal.Set(wantRow)
		})
		h.Settle()
		noErrors(t, h)

		if got := truthFindNode(h, "host-txt").text; got != fmt.Sprintf("host:%d", iter+2) {
			t.Fatalf("iter %d: host text = %q, want host:%d", iter, got, iter+2)
		}
		if got := truthFindNode(h, "hm-txt").text; got != fmt.Sprintf("hm:%d:%d", iter+2, wantMemo) {
			t.Fatalf("iter %d: nested Memo text = %q, want hm:%d:%d", iter, got, iter+2, wantMemo)
		}
		if got := truthFindNode(h, "fe-txt").text; got != fmt.Sprintf("r0:%d:%s", iter+2, wantRow) {
			t.Fatalf("iter %d: nested ForEach text = %q, want r0:%d:%s", iter, got, iter+2, wantRow)
		}

		var postErr string
		h.do(func() {
			e := h.w.views[root]
			if len(h.w.retiredChildren) != 0 {
				postErr = fmt.Sprintf("iter %d: retiredChildren not drained on commit: len=%d", iter, len(h.w.retiredChildren))
				return
			}
			if grp := h.w.componentChildren[e][retiredHostOut]; len(grp) != 0 {
				postErr = fmt.Sprintf("iter %d: retired host group %d leaked after commit: %v", iter, retiredHostOut, grp)
				return
			}
			// Only live groups should remain: root.output + host.output + forEachSlot.output + row.output + skipSlot(no children => 0).
			liveOut := map[uint64]bool{e.output: true}
			for _, r := range e.comps {
				if r.output != 0 {
					liveOut[r.output] = true
				}
			}
			for out, grp := range h.w.componentChildren[e] {
				if len(grp) != 0 && !liveOut[out] {
					postErr = fmt.Sprintf("iter %d: stale dead group %d remained in componentChildren: %v", iter, out, grp)
					return
				}
			}
		})
		if postErr != "" {
			t.Fatal(postErr)
		}
	}

	// Two consecutive failures with no intermediate commit must also leave zero retired/candidate residue before recovery.
	var retiredHostOut, candHostOut1, candHostOut2 uint64
	candHostOut = 0
	sawStagedMemo, sawStagedForEach = false, false
	runsBeforeConsec1 := panicCanvasRuns
	h.do(func() {
		e := h.w.views[root]
		retiredHostOut = e.comps[host].output
		hostVer.Set(10)
		memoVer.Set(100)
		rowVal.Set("consec1")
		failVal.Set(true)
	})
	h.Settle()
	if errs := h.Errors(); len(errs) != 1 || errs[0].Error() != wantPanicErr {
		t.Fatalf("consecutive fail 1: expected exact error %q, got %v", wantPanicErr, errs)
	}
	if panicCanvasRuns != runsBeforeConsec1+1 || candHostOut == 0 || candHostOut == retiredHostOut || !sawStagedMemo || !sawStagedForEach {
		t.Fatalf("consecutive fail 1 preconditions mismatch: runs=%d->%d cand=%d retired=%d memo=%v fe=%v",
			runsBeforeConsec1, panicCanvasRuns, candHostOut, retiredHostOut, sawStagedMemo, sawStagedForEach)
	}
	candHostOut1 = candHostOut
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	var consecErr1 string
	h.do(func() {
		consecErr1 = checkRolledBackState("consecutive fail 1", h.w.views[root], retiredHostOut, []uint64{candHostOut1})
	})
	if consecErr1 != "" {
		t.Fatal(consecErr1)
	}

	// Second failure immediately after first failure (no success commit in between), advancing hostVer/memoVer/rowVal.
	candHostOut = 0
	sawStagedMemo, sawStagedForEach = false, false
	runsBeforeConsec2 := panicCanvasRuns
	h.do(func() {
		hostVer.Set(11)
		memoVer.Set(101)
		rowVal.Set("consec2")
	})
	h.Settle()
	if errs := h.Errors(); len(errs) != 1 || errs[0].Error() != wantPanicErr {
		t.Fatalf("consecutive fail 2: expected exact error %q, got %v", wantPanicErr, errs)
	}
	if panicCanvasRuns != runsBeforeConsec2+1 || candHostOut == 0 || candHostOut == retiredHostOut || candHostOut == candHostOut1 || !sawStagedMemo || !sawStagedForEach {
		t.Fatalf("consecutive fail 2 preconditions mismatch: runs=%d->%d cand=%d (prev %d retired %d) memo=%v fe=%v",
			runsBeforeConsec2, panicCanvasRuns, candHostOut, candHostOut1, retiredHostOut, sawStagedMemo, sawStagedForEach)
	}
	candHostOut2 = candHostOut
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	var consecErr2 string
	h.do(func() {
		consecErr2 = checkRolledBackState("consecutive fail 2", h.w.views[root], retiredHostOut, []uint64{candHostOut1, candHostOut2})
	})
	if consecErr2 != "" {
		t.Fatal(consecErr2)
	}

	// Now recover once after consecutive failures and confirm clean commit of latest state.
	h.do(func() { failVal.Set(false) })
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "host-txt").text; got != "host:11" {
		t.Fatalf("post-consecutive-fail host text = %q, want host:11", got)
	}
	if got := truthFindNode(h, "hm-txt").text; got != "hm:11:101" {
		t.Fatalf("post-consecutive-fail nested Memo text = %q, want hm:11:101", got)
	}
	if got := truthFindNode(h, "fe-txt").text; got != "r0:11:consec2" {
		t.Fatalf("post-consecutive-fail nested ForEach text = %q, want r0:11:consec2", got)
	}
	var consecPostErr string
	h.do(func() {
		e := h.w.views[root]
		if len(h.w.retiredChildren) != 0 {
			consecPostErr = fmt.Sprintf("post-consecutive-fail retiredChildren leaked: %d", len(h.w.retiredChildren))
			return
		}
		if grp := h.w.componentChildren[e][retiredHostOut]; len(grp) != 0 {
			consecPostErr = fmt.Sprintf("post-consecutive-fail retired group %d leaked: %v", retiredHostOut, grp)
			return
		}
	})
	if consecPostErr != "" {
		t.Fatal(consecPostErr)
	}

	// Independent updates to nested Memo and ForEach children must succeed without re-running Host.Build.
	buildsBeforeSubUpdates := hostBuilds
	h.do(func() {
		memoVer.Set(99)
		rowVal.Set("v-sub")
	})
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && hostBuilds != buildsBeforeSubUpdates {
		t.Fatalf("Host.Build re-ran on independent child Value update: %d -> %d", buildsBeforeSubUpdates, hostBuilds)
	}
	if got := truthFindNode(h, "hm-txt").text; got != "hm:11:99" {
		t.Fatalf("independent Memo update text = %q, want hm:11:99", got)
	}
	if got := truthFindNode(h, "fe-txt").text; got != "r0:11:v-sub" {
		t.Fatalf("independent ForEach row update text = %q, want r0:11:v-sub", got)
	}
}

type proxyRingModel struct {
	target *customTestModel
}

func (p *proxyRingModel) Len() int                      { return p.target.Len() }
func (p *proxyRingModel) Key(i int) string              { return p.target.Key(i) }
func (p *proxyRingModel) Item(i int) customRingItem     { return p.target.Item(i) }
func (p *proxyRingModel) modelNotifier() *ModelNotifier { return &p.target.ModelNotifier }

func testModelRowSubs(m *customTestModel, key string) int {
	b := m.rowBuckets[key]
	if b == nil {
		return 0
	}
	return valueSubscriberCount(&b.source)
}

func TestForEachNotifierSwitchAcrossPassesUsesCurrentSource(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		newSyncedModel := func(prefix string) *customTestModel {
			cm := &customTestModel{items: []customRingItem{
				{id: "k0", text: prefix + "0"},
				{id: "k1", text: prefix + "1"},
			}}
			// Match logSeq across both independent models while keeping identical length and keys.
			cm.items = append(cm.items, customRingItem{id: "tmp", text: "tmp"})
			cm.NotifyInserted(2, 1)
			cm.items = cm.items[:2]
			cm.NotifyRemoved(2, 1)
			return cm
		}

		// Exact reuseWhole proof: invalidate root so Pass 1 enters Embed(listView),
		// keeping listView clean, and sample all reuseWhole/keepView invariants inside OnSizeChange
		// before switching proxy.target to modelB.
		t.Run("ExactReuseWholePass1Pass2SwitchesToB", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			if modelA.logSeq != modelB.logSeq {
				t.Fatalf("precondition failed: A.logSeq=%d B.logSeq=%d", modelA.logSeq, modelB.logSeq)
			}
			proxy := &proxyRingModel{target: modelA}
			var watchW Value[float32]
			var rootBump Value[int]
			watchW.Set(10)
			rootBump.Set(0)
			watchCalls := 0
			listRenders := 0
			rowBuilds := map[string]int{}
			rowPassSeqs := map[string][]uint64{}

			listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					listRenders++
				}
				return Div().ID("list-host").Column().Child(
					ForEach[customRingItem](proxy, func(cx *Cx, it customRingItem) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							rowBuilds[it.id]++
							rowPassSeqs[it.id] = append(rowPassSeqs[it.id], cx.w.passSeq)
						}
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})}
			var (
				h              *Headless
				targetPass1    uint64
				pass0          uint64
				listOut0       uint64
				listBuild0     *viewBuildCache
				feCache0       *viewBuildCache
				renders0       int
				r0Builds0      int
				r1Builds0      int
				samplePass1Err string
			)
			watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 {
						watchCalls++
						// Sample exact Pass 1 keepView/reuseWhole state BEFORE switching source.
						w := h.w
						e := w.views[listView]
						if w.passSeq != targetPass1 {
							samplePass1Err = fmt.Sprintf("passSeq = %d, want targetPass1 %d", w.passSeq, targetPass1)
						} else if e.build != listBuild0 {
							samplePass1Err = fmt.Sprintf("listView build cache replaced before switch: %p -> %p", listBuild0, e.build)
						} else if listBuild0.used != targetPass1 {
							samplePass1Err = fmt.Sprintf("listBuild0.used = %d, want targetPass1 %d (reuseView keepView)", listBuild0.used, targetPass1)
						} else if listBuild0.stale {
							samplePass1Err = "listBuild0.stale = true on reuseWhole"
						} else if len(listBuild0.inner) != 0 {
							samplePass1Err = fmt.Sprintf("len(listBuild0.inner) = %d, want 0", len(listBuild0.inner))
						} else if e.output != listOut0 {
							samplePass1Err = fmt.Sprintf("listView output = %d, want %d", e.output, listOut0)
						} else if e.pass != 0 {
							samplePass1Err = fmt.Sprintf("e.pass = %d, want 0 on keepView reuseWhole", e.pass)
						} else if !w.verifyNotify && listRenders != renders0 {
							samplePass1Err = fmt.Sprintf("listView Render ran in Pass 1: %d -> %d", renders0, listRenders)
						} else if !w.verifyNotify && (rowBuilds["k0"] != r0Builds0 || rowBuilds["k1"] != r1Builds0) {
							samplePass1Err = fmt.Sprintf("rows rebuilt in Pass 1 reuseWhole: k0 %d->%d k1 %d->%d",
								r0Builds0, rowBuilds["k0"], r1Builds0, rowBuilds["k1"])
						} else if len(feCache0.views) < 2 || feCache0.views[0].used != pass0 || feCache0.views[1].used != pass0 {
							samplePass1Err = fmt.Sprintf("expected keepView not to visit row caches (pass0=%d): v0=%d v1=%d",
								pass0, feCache0.views[0].used, feCache0.views[1].used)
						}
						proxy.target = modelB
					}
				})
			})}
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = rootBump.Get(cx)
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
			})}

			h = NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "A0" {
				t.Fatalf("initial k0 = %q, want A0", got)
			}

			var slot *forEachSlot
			h.do(func() {
				pass0 = h.w.passSeq
				targetPass1 = pass0 + 1
				renders0 = listRenders
				r0Builds0 = rowBuilds["k0"]
				r1Builds0 = rowBuilds["k1"]
				listOut0 = h.w.views[listView].output
				listBuild0 = h.w.views[listView].build
				if listBuild0 == nil || !listBuild0.safe || !listBuild0.hasForEachBelow || len(listBuild0.views) != 1 {
					t.Fatalf("unexpected listBuild0 summary: %+v", listBuild0)
				}
				feCache0 = listBuild0.views[0]
				for _, s := range h.w.forEaches {
					slot = s
				}
				clear(rowPassSeqs)
				// Force root re-render so Pass 1 directly enters Embed(listView) -> reuseWhole(keepView).
				rootBump.Set(1)
				watchW.Set(25)
			})
			h.Settle()
			noErrors(t, h)
			if samplePass1Err != "" {
				t.Fatalf("Pass 1 reuseWhole sampling assertion failed: %s", samplePass1Err)
			}
			if watchCalls != 1 {
				t.Fatalf("OnSizeChange watchCalls = %d, want 1", watchCalls)
			}
			if !h.w.verifyNotify && listRenders != renders0 {
				t.Fatalf("listView unexpectedly re-rendered (%d -> %d)", renders0, listRenders)
			}
			for _, k := range []string{"k0", "k1"} {
				seqs := rowPassSeqs[k]
				if !h.w.verifyNotify && (len(seqs) != 1 || seqs[0] <= targetPass1) {
					t.Fatalf("row %s passSeqs=%v, expected pass1(<=%d) skipped and pass2 rebuilt", k, seqs, targetPass1)
				}
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0" {
				t.Fatalf("switched k0 = %q, want B0", got)
			}
			if got := truthFindNode(h, "root/list-host/fe/k1/lbl").text; got != "B1" {
				t.Fatalf("switched k1 = %q, want B1", got)
			}

			var subErr string
			h.do(func() {
				if got := h.w.views[listView].output; got != listOut0 {
					subErr = fmt.Sprintf("listView output changed across notifier switch: %d -> %d", listOut0, got)
					return
				}
				if slot.committedNotifier != &modelB.ModelNotifier {
					subErr = fmt.Sprintf("committedNotifier = %p, want modelB (%p)", slot.committedNotifier, &modelB.ModelNotifier)
					return
				}
				if valueSubscriberCount(&modelA.structSrc) != 0 || testModelRowSubs(modelA, "k0") != 0 || testModelRowSubs(modelA, "k1") != 0 {
					subErr = fmt.Sprintf("stale modelA subs retained: struct=%d k0=%d k1=%d",
						valueSubscriberCount(&modelA.structSrc), testModelRowSubs(modelA, "k0"), testModelRowSubs(modelA, "k1"))
					return
				}
				if valueSubscriberCount(&modelB.structSrc) != 1 || testModelRowSubs(modelB, "k0") != 1 || testModelRowSubs(modelB, "k1") != 1 {
					subErr = fmt.Sprintf("missing modelB subs: struct=%d k0=%d k1=%d",
						valueSubscriberCount(&modelB.structSrc), testModelRowSubs(modelB, "k0"), testModelRowSubs(modelB, "k1"))
				}
			})
			if subErr != "" {
				t.Fatal(subErr)
			}

			b0Before := rowBuilds["k0"]
			h.do(func() {
				modelA.items[0].text = "A0-ignored"
				modelA.NotifyChanged("k0")
			})
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && rowBuilds["k0"] != b0Before {
				t.Fatalf("stale modelA.NotifyChanged rebuilt row k0 (%d -> %d)", b0Before, rowBuilds["k0"])
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0" {
				t.Fatalf("stale modelA.NotifyChanged altered text to %q", got)
			}

			h.do(func() {
				modelB.items[0].text = "B0-live"
				modelB.NotifyChanged("k0")
			})
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0-live" {
				t.Fatalf("modelB.NotifyChanged failed to update row k0: got %q", got)
			}
		})

		// Parent reusePath fixture: root never dirties, ChildA invalidates
		// forcing root.pathTodo while ChildB (listView) is kept without visit in Pass 1 and
		// silently switches proxy -> modelB for Pass 2 (where ChildA again invalidates -> pathTodo rejects).
		t.Run("ParentReusePathSkippedChildBSwitchesToB", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			var watchW Value[float32]
			var pass2Tag Value[string]
			watchW.Set(10)
			pass2Tag.Set("p1")
			rootRenders := 0
			listRenders := 0

			listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					listRenders++
				}
				return Div().ID("list-host").Column().Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})}
			watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = pass2Tag.Get(cx)
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 {
						proxy.target = modelB
						// Keep root dirty=false while forcing watchView into root.inner in Pass 2 too.
						pass2Tag.Set("p2")
					}
				})
			})}
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					rootRenders++
				}
				return Div().ID("root").Column().Child(Embed(watchView), Embed(listView))
			})}

			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			root0, list0 := rootRenders, listRenders
			h.do(func() { watchW.Set(25) })
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && (rootRenders != root0 || listRenders != list0) {
				t.Fatalf("unexpected renders on parent reusePath sibling switch: root %d->%d list %d->%d",
					root0, rootRenders, list0, listRenders)
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0" {
				t.Fatalf("reusePath switched k0 = %q, want B0", got)
			}
			if got := truthFindNode(h, "root/list-host/fe/k1/lbl").text; got != "B1" {
				t.Fatalf("reusePath switched k1 = %q, want B1", got)
			}
		})

		// Switch A -> B -> A across 3 passes, verified under both reuseWhole Pass 1 and row-update Pass 1.
		for _, reuseWholePass1 := range []bool{false, true} {
			suffix := "with_pass1_row_update"
			if reuseWholePass1 {
				suffix = "with_pass1_exact_reuse_whole"
			}
			t.Run("SwitchAtoBThenAWithinPasses/"+suffix, func(t *testing.T) {
				modelA := newSyncedModel("A")
				modelB := newSyncedModel("B")
				proxy := &proxyRingModel{target: modelA}
				var watchW, rootBump Value[float32]
				watchW.Set(10)
				rootBump.Set(0)
				listRenders := 0
				var seenPasses []uint64
				var stepOrder []string

				listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					if !cx.w.verifying() && !cx.w.rechecking {
						listRenders++
					}
					return Div().ID("list-host").Column().Child(
						ForEach[customRingItem](proxy, func(cx *Cx, it customRingItem) Element {
							if !cx.w.verifying() && !cx.w.rechecking && it.id == "k0" {
								seenPasses = append(seenPasses, cx.w.passSeq)
							}
							return Text(it.text).ID("lbl")
						}).ID("fe"),
					)
				})}
				watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
						switch sz.Width {
						case 25:
							stepOrder = append(stepOrder, "pass1->2:B")
							proxy.target = modelB
							watchW.Set(40)
						case 40:
							stepOrder = append(stepOrder, "pass2->3:A")
							proxy.target = modelA
						}
					})
				})}
				root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					_ = rootBump.Get(cx)
					return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
				})}

				h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				seenPasses = nil
				renders0 := listRenders

				h.do(func() {
					if reuseWholePass1 {
						rootBump.Set(1)
					} else {
						modelA.NotifyChanged("k0")
					}
					watchW.Set(25)
				})
				h.Settle()
				noErrors(t, h)

				if len(stepOrder) != 2 || stepOrder[0] != "pass1->2:B" || stepOrder[1] != "pass2->3:A" {
					t.Fatalf("unexpected pass transition sequence: %v", stepOrder)
				}
				if !h.w.verifyNotify && listRenders != renders0 {
					t.Fatalf("listView unexpectedly re-rendered (%d -> %d)", renders0, listRenders)
				}
				wantPasses := 3
				if reuseWholePass1 {
					wantPasses = 2
				}
				if !h.w.verifyNotify {
					if len(seenPasses) != wantPasses {
						t.Fatalf("expected %d distinct row passes on A->B->A transition, got %v", wantPasses, seenPasses)
					}
					for i := 1; i < len(seenPasses); i++ {
						if seenPasses[i] == seenPasses[i-1] {
							t.Fatalf("expected strictly distinct passSeqs, got %v", seenPasses)
						}
					}
				} else if uniquePasses := slices.Compact(slices.Clone(seenPasses)); len(uniquePasses) != wantPasses {
					t.Fatalf("expected %d distinct row passes under verifyNotify on A->B->A transition, got %v (raw %v)", wantPasses, uniquePasses, seenPasses)
				}
				if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "A0" {
					t.Fatalf("A->B->A final text = %q, want A0", got)
				}
				var subErr string
				h.do(func() {
					var slot *forEachSlot
					for _, s := range h.w.forEaches {
						slot = s
					}
					if slot.committedNotifier != &modelA.ModelNotifier {
						subErr = fmt.Sprintf("committedNotifier = %p, want modelA (%p)", slot.committedNotifier, &modelA.ModelNotifier)
						return
					}
					if valueSubscriberCount(&modelB.structSrc) != 0 || testModelRowSubs(modelB, "k0") != 0 {
						subErr = fmt.Sprintf("modelB retained stale subs after A->B->A: struct=%d k0=%d",
							valueSubscriberCount(&modelB.structSrc), testModelRowSubs(modelB, "k0"))
						return
					}
					if valueSubscriberCount(&modelA.structSrc) != 1 || testModelRowSubs(modelA, "k0") != 1 {
						subErr = fmt.Sprintf("modelA missing subs after A->B->A: struct=%d k0=%d",
							valueSubscriberCount(&modelA.structSrc), testModelRowSubs(modelA, "k0"))
					}
				})
				if subErr != "" {
					t.Fatal(subErr)
				}
			})
		}

		// Failure Fixture A (exact single failure, no Value.Set inter-pass retry):
		t.Run("ExactSingleFailureSwitchAtoBPass2CanvasPanic", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			var watchW Value[float32]
			var rootBump Value[int]
			watchW.Set(10)
			rootBump.Set(0)
			panicPass2 := false
			armFail := false
			pass2SawB := false
			canvasExecs := 0

			listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("list-host").Column().Child(
					ForEach[customRingItem](proxy, func(cx *Cx, it customRingItem) Element {
						if armFail && !cx.w.verifying() && !cx.w.rechecking && it.id == "k0" && it.text == "B0" {
							pass2SawB = true
						}
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})}
			watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 {
						proxy.target = modelB
						if armFail {
							panicPass2 = true
						}
					}
				})
			})}
			faultView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Canvas(func(*Painter) {
					if !cx.w.verifying() && !cx.w.rechecking && panicPass2 {
						canvasExecs++
						panic("boom pass2 notifier switch")
					}
				}).ID("fault-canvas").Size(10)
			})}
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = rootBump.Get(cx)
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView), Embed(faultView))
			})}

			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			var (
				slot       *forEachSlot
				rows0      []*forEachRowEntry
				byKey0     map[string]*forEachRowEntry
				seq0       uint64
				built0     builtComponent
				rowPos0    []int
				rowVer0    []uint64
				rowOut0    []uint64
				rowParOut0 []uint64
			)
			h.do(func() {
				for _, s := range h.w.forEaches {
					slot = s
				}
				rows0 = slices.Clone(slot.committedRows)
				byKey0 = maps.Clone(slot.committedByKey)
				seq0 = slot.committedSeq
				built0 = slot.committedBuilt
				for _, r := range rows0 {
					rowPos0 = append(rowPos0, r.committedPos)
					rowVer0 = append(rowVer0, r.committedVer)
					rowOut0 = append(rowOut0, r.committedBuilt.output)
					rowParOut0 = append(rowParOut0, r.committedBuilt.parentOutput)
				}
			})

			errCursor := len(h.Errors())
			h.do(func() {
				armFail = true
				rootBump.Set(1)
				watchW.Set(25)
			})
			h.Settle()

			newErrs := h.Errors()[errCursor:]
			errCursor += len(newErrs)
			const wantErr = "ui: panic while building frame: boom pass2 notifier switch"
			if len(newErrs) != 1 || newErrs[0].Error() != wantErr {
				t.Fatalf("expected exact single error %q (no auto-retry), got %v", wantErr, newErrs)
			}
			if canvasExecs != 1 {
				t.Fatalf("fault Canvas executions = %d, want 1", canvasExecs)
			}
			if !pass2SawB {
				t.Fatal("expected pass2 to rebuild ForEach from modelB before Canvas panic")
			}

			var rbErr string
			h.do(func() {
				adp, ok := slot.committedAdapter.(forEachTypedAdapter[customRingItem])
				if slot.committedNotifier != &modelA.ModelNotifier || slot.committedSeq != seq0 || !ok || adp.model != proxy {
					rbErr = fmt.Sprintf("committed notifier/seq/adapter altered: not=%p seq=%d ok=%v", slot.committedNotifier, slot.committedSeq, ok)
					return
				}
				if slot.committedBuilt.output != built0.output || slot.committedBuilt.parentOutput != built0.parentOutput {
					rbErr = "committedBuilt outputs altered"
					return
				}
				if !slices.Equal(slot.committedRows, rows0) || len(slot.committedByKey) != len(byKey0) {
					rbErr = "committedRows or committedByKey altered on rollback"
					return
				}
				for i, r := range slot.committedRows {
					if byKey0[r.key] != r || r.committedPos != rowPos0[i] || r.committedVer != rowVer0[i] ||
						r.committedBuilt.output != rowOut0[i] || r.committedBuilt.parentOutput != rowParOut0[i] {
						rbErr = fmt.Sprintf("row %d committed fields altered", i)
						return
					}
				}
				if slot.stagedNotifier != nil || slot.stagedRows != nil || slot.stagedByKey != nil || len(slot.stagedAdded) != 0 || slot.stagedSeq != 0 || slot.stagedRebuilt || slot.stagedSpliced {
					rbErr = "staged fields not cleared on rollback"
					return
				}
				if valueSubscriberCount(&modelA.structSrc) != 1 || testModelRowSubs(modelA, "k0") != 1 || testModelRowSubs(modelA, "k1") != 1 {
					rbErr = "modelA committed subscriptions lost on rollback"
					return
				}
				if valueSubscriberCount(&modelB.structSrc) != 0 || testModelRowSubs(modelB, "k0") != 0 || testModelRowSubs(modelB, "k1") != 0 {
					rbErr = "modelB candidate subscriptions leaked after rollback"
				}
			})
			if rbErr != "" {
				t.Fatal(rbErr)
			}

			// Explicit recovery after clearing panic flag.
			h.do(func() {
				armFail = false
				panicPass2 = false
				h.w.invalidate(faultView)
			})
			h.Settle()
			if recErrs := h.Errors()[errCursor:]; len(recErrs) != 0 {
				t.Fatalf("unexpected recovery errors: %v", recErrs)
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0" {
				t.Fatalf("recovered text = %q, want B0", got)
			}
			var postErr string
			h.do(func() {
				if slot.committedNotifier != &modelB.ModelNotifier {
					postErr = fmt.Sprintf("recovered committedNotifier = %p, want modelB", slot.committedNotifier)
					return
				}
				if testModelRowSubs(modelA, "k0") != 0 || testModelRowSubs(modelB, "k0") != 1 {
					postErr = fmt.Sprintf("unexpected post-recovery subs: A=%d B=%d", testModelRowSubs(modelA, "k0"), testModelRowSubs(modelB, "k0"))
				}
			})
			if postErr != "" {
				t.Fatal(postErr)
			}
		})

		// Failure Fixture B (real inter-pass Value.Set invalidation triggering controlled auto-retry):
		t.Run("InterPassAutoRetryFailureSwitchAtoBAllErrorsCheckedInOrder", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			var watchW, rootBump Value[float32]
			var failInPass2 Value[bool]
			watchW.Set(10)
			rootBump.Set(0)
			failInPass2.Set(false)
			armFail := false
			type failTrace struct {
				seq               int
				passSeq           uint64
				curNotifier       *ModelNotifier
				committedNotifier *ModelNotifier
			}
			var traces []failTrace
			var h *Headless
			var slot *forEachSlot

			listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("list-host").Column().Child(
					ForEach[customRingItem](proxy, func(cx *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})}
			watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 {
						proxy.target = modelB
						if armFail {
							failInPass2.Set(true)
						}
					}
				})
			})}
			faultView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				if failInPass2.Get(cx) {
					return Canvas(func(*Painter) {
						if !cx.w.verifying() && !cx.w.rechecking {
							traces = append(traces, failTrace{
								seq:               len(traces) + 1,
								passSeq:           cx.w.passSeq,
								curNotifier:       proxy.modelNotifier(),
								committedNotifier: slot.committedNotifier,
							})
							// Stop after auto-retry (exec #2) so Settle stabilizes deterministically.
							if len(traces) >= 2 {
								armFail = false
							}
							panic("boom pass2 notifier switch")
						}
					}).Size(10)
				}
				return Div().ID("fault-ok").Size(10)
			})}
			root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				_ = rootBump.Get(cx)
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView), Embed(faultView))
			})}

			h = NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				for _, s := range h.w.forEaches {
					slot = s
				}
			})

			errCursor := len(h.Errors())
			h.do(func() {
				armFail = true
				rootBump.Set(1)
				watchW.Set(25)
			})
			h.Settle()

			// OnSizeChange did failInPass2.Set(true) in interPass -> Pass 2 fails -> replayInterPass
			// schedules automatic retry frame while failInPass2 is still true -> fails again -> stops when we wait or reset:
			// Note: since failInPass2 stayed true until we disarm below, check exact error count and sequence.
			newErrs := h.Errors()[errCursor:]
			errCursor += len(newErrs)
			const wantErr = "ui: panic while building frame: boom pass2 notifier switch"
			if len(newErrs) != 2 {
				t.Fatalf("expected exactly 2 sequential errors (pass2 + inter-pass retry), got %d: %v", len(newErrs), newErrs)
			}
			for i, err := range newErrs {
				if err.Error() != wantErr {
					t.Fatalf("error[%d] = %q, want exact %q", i, err.Error(), wantErr)
				}
			}
			if len(traces) != 2 || traces[0].curNotifier != &modelB.ModelNotifier || traces[1].curNotifier != &modelB.ModelNotifier ||
				traces[0].committedNotifier != &modelA.ModelNotifier || traces[1].committedNotifier != &modelA.ModelNotifier ||
				traces[0].passSeq >= traces[1].passSeq {
				t.Fatalf("unexpected failure traces: %+v", traces)
			}

			var rbErr string
			h.do(func() {
				if slot.committedNotifier != &modelA.ModelNotifier {
					rbErr = fmt.Sprintf("committedNotifier altered: %p", slot.committedNotifier)
					return
				}
				if valueSubscriberCount(&modelB.structSrc) != 0 || testModelRowSubs(modelB, "k0") != 0 {
					rbErr = "modelB leaked subscriptions after sequential rollbacks"
					return
				}
				if valueSubscriberCount(&modelA.structSrc) != 1 || testModelRowSubs(modelA, "k0") != 1 {
					rbErr = "modelA lost committed subscriptions after sequential rollbacks"
				}
			})
			if rbErr != "" {
				t.Fatal(rbErr)
			}

			h.do(func() { failInPass2.Set(false) })
			h.Settle()
			if recErrs := h.Errors()[errCursor:]; len(recErrs) != 0 {
				t.Fatalf("unexpected recovery errors: %v", recErrs)
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B0" {
				t.Fatalf("recovered text = %q, want B0", got)
			}
		})
	})
}

type guardedProxyModel struct {
	target        ListModel[customRingItem]
	notifierCalls int
	lenCalls      int
	detached      bool
	panicMsg      string
}

func (p *guardedProxyModel) Len() int {
	p.lenCalls++
	if p.target == nil {
		return 0
	}
	return p.target.Len()
}

func (p *guardedProxyModel) Key(i int) string {
	return p.target.Key(i)
}

func (p *guardedProxyModel) Item(i int) customRingItem {
	return p.target.Item(i)
}

func (p *guardedProxyModel) modelNotifier() *ModelNotifier {
	p.notifierCalls++
	if p.panicMsg != "" {
		panic(p.panicMsg)
	}
	if p.detached || p.target == nil {
		return nil
	}
	if om, ok := p.target.(observableListModel); ok {
		return om.modelNotifier()
	}
	return nil
}

type plainRingSliceModel []customRingItem

func (m plainRingSliceModel) Len() int                  { return len(m) }
func (m plainRingSliceModel) Key(i int) string          { return m[i].id }
func (m plainRingSliceModel) Item(i int) customRingItem { return m[i] }

func TestForEachNotifierSwitchAndNestingMatrix(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		newSyncedModel := func(prefix string, keys ...string) *customTestModel {
			if len(keys) == 0 {
				keys = []string{"k0", "k1"}
			}
			items := make([]customRingItem, len(keys))
			for i, k := range keys {
				items[i] = customRingItem{id: k, text: prefix + ":" + k}
			}
			return &customTestModel{items: items}
		}

		t.Run("InitialBuildPass1ToPass2SwitchesBeforeFirstCommit", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			switched := false

			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
					Div().ID("watch").Width(25).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
						if !switched && sz.Width == 25 {
							switched = true
							proxy.target = modelB
						}
					}),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if !switched {
				t.Fatal("OnSizeChange did not fire during initial frame layout")
			}
			if got := truthFindNode(h, "root/fe/k0/lbl").text; got != "B:k0" {
				t.Fatalf("switched list text = %q, want B:k0", got)
			}
			var subErr string
			h.do(func() {
				if valueSubscriberCount(&modelA.structSrc) != 0 || testModelRowSubs(modelA, "k0") != 0 {
					subErr = "modelA leaked subscriptions before first commit"
					return
				}
				if valueSubscriberCount(&modelB.structSrc) != 1 || testModelRowSubs(modelB, "k0") != 1 {
					subErr = "modelB missing subscriptions after initial pass1->pass2 switch"
				}
			})
			if subErr != "" {
				t.Fatal(subErr)
			}
		})

		t.Run("Pass1RowUpdatePass2NotifierSwitch", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			var watchW Value[float32]
			watchW.Set(10)
			rowBuilds := map[string]int{}

			listView := newView(func(*Cx) Element {
				return Div().ID("list-host").Child(
					ForEach[customRingItem](proxy, func(cx *Cx, it customRingItem) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							rowBuilds[it.id]++
						}
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			watchView := newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 {
						proxy.target = modelB
					}
				})
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				modelA.items[0].text = "A-row-upd"
				modelA.NotifyChanged("k0")
				watchW.Set(25)
			})
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B:k0" {
				t.Fatalf("unnotified switched k0 = %q, want B:k0", got)
			}
			if got := truthFindNode(h, "root/list-host/fe/k1/lbl").text; got != "B:k1" {
				t.Fatalf("unnotified switched k1 = %q, want B:k1", got)
			}
		})

		t.Run("Pass1SplicePass2NotifierSwitch", func(t *testing.T) {
			for _, directBuildPass1 := range []bool{false, true} {
				name := "ForEachSplicePathInPass1"
				if directBuildPass1 {
					name = "DirectBuildForEachChildSpliceInPass1ThenReuseWholePass2"
				}
				t.Run(name, func(t *testing.T) {
					modelA := newSyncedModel("A")
					modelB := newSyncedModel("B", "b0", "b1", "b2")
					proxy := &proxyRingModel{target: modelA}
					var watchW Value[float32]
					var rootBump Value[int]
					watchW.Set(10)
					rootBump.Set(0)

					listView := newView(func(*Cx) Element {
						return Div().ID("list-host").Child(
							ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
								return Text(it.text).ID("lbl")
							}).ID("fe"),
						)
					})
					watchView := newView(func(cx *Cx) Element {
						return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width == 25 {
								proxy.target = modelB
							}
						})
					})
					root := newView(func(cx *Cx) Element {
						_ = rootBump.Get(cx)
						return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
					})
					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					h.do(func() {
						modelA.items = append(modelA.items, customRingItem{id: "k2", text: "A:k2"})
						modelA.NotifyInserted(2, 1)
						if directBuildPass1 {
							rootBump.Set(1)
						}
						watchW.Set(25)
					})
					h.Settle()
					noErrors(t, h)
					if got := truthFindNode(h, "root/list-host/fe/b0/lbl").text; got != "B:b0" {
						t.Fatalf("rebuilt key-changed row b0 = %q, want B:b0", got)
					}
					if got := truthFindNode(h, "root/list-host/fe/b2/lbl").text; got != "B:b2" {
						t.Fatalf("rebuilt key-changed row b2 = %q, want B:b2", got)
					}
					if n := truthFindNode(h, "root/list-host/fe/k0/lbl"); n != nil {
						t.Fatalf("stale k0 node retained after key-set switch: %+v", n)
					}
				})
			}
		})

		t.Run("NilToNonNilAndNonNilToNilNotifier", func(t *testing.T) {
			modelA := newSyncedModel("A")
			plainB := plainRingSliceModel{
				{id: "k0", text: "Plain:k0"},
				{id: "k1", text: "Plain:k1"},
			}
			proxy := &guardedProxyModel{target: modelA}
			var watchW Value[float32]
			var rootBump Value[int]
			watchW.Set(10)
			rootBump.Set(0)
			phase := 0

			listView := newView(func(*Cx) Element {
				return Div().ID("list-host").Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			watchView := newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					switch {
					case phase == 1 && sz.Width == 25:
						proxy.target = plainB
					case phase == 2 && sz.Width == 40:
						proxy.target = modelA
					}
				})
			})
			root := newView(func(cx *Cx) Element {
				_ = rootBump.Get(cx)
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			// Non-nil (modelA) -> nil (plainB)
			h.do(func() {
				phase = 1
				rootBump.Set(1)
				watchW.Set(25)
			})
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "Plain:k0" {
				t.Fatalf("non-nil->nil k0 = %q, want Plain:k0", got)
			}
			var subErr string
			h.do(func() {
				if valueSubscriberCount(&modelA.structSrc) != 0 || testModelRowSubs(modelA, "k0") != 0 {
					subErr = "modelA retained subscriptions after switch to nil notifier"
				}
			})
			if subErr != "" {
				t.Fatal(subErr)
			}

			// nil (plainB) -> non-nil (modelA)
			h.do(func() {
				modelA.items[0].text = "A2:k0"
				phase = 2
				rootBump.Set(2)
				watchW.Set(40)
			})
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "A2:k0" {
				t.Fatalf("nil->non-nil k0 = %q, want A2:k0", got)
			}
			h.do(func() {
				if valueSubscriberCount(&modelA.structSrc) != 1 || testModelRowSubs(modelA, "k0") != 1 {
					subErr = "modelA missing subscriptions after nil->non-nil switch"
				}
			})
			if subErr != "" {
				t.Fatal(subErr)
			}
		})

		t.Run("DetachedProxyUnmountedByOwnerNotifyZeroAdapterCalls", func(t *testing.T) {
			modelA := newSyncedModel("A")
			proxy := &guardedProxyModel{target: modelA}
			showList := true

			listOwner := newView(func(*Cx) Element {
				if !showList {
					return Div().ID("empty").Child(Text("removed").ID("lbl"))
				}
				return Div().ID("list-host").Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Child(Embed(listOwner))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				showList = false
				proxy.detached = true
				proxy.notifierCalls = 0
				proxy.lenCalls = 0
				h.w.invalidate(listOwner)
			})
			h.Settle()
			noErrors(t, h)
			if proxy.notifierCalls != 0 || proxy.lenCalls != 0 {
				t.Fatalf("detached proxy accessed on unmount: notifierCalls=%d lenCalls=%d", proxy.notifierCalls, proxy.lenCalls)
			}
			var subErr string
			h.do(func() {
				if len(h.w.forEaches) != 0 || valueSubscriberCount(&modelA.structSrc) != 0 {
					subErr = fmt.Sprintf("forEaches=%d subs=%d after unmount", len(h.w.forEaches), valueSubscriberCount(&modelA.structSrc))
				}
			})
			if subErr != "" {
				t.Fatal(subErr)
			}
		})

		t.Run("DetachedProxyUnmountedBySetLayoutDirectionZeroAdapterCalls", func(t *testing.T) {
			modelA := newSyncedModel("A")
			proxy := &guardedProxyModel{target: modelA}
			root := newView(func(cx *Cx) Element {
				// Root starts clean on LTR and conditionally drops ForEach when switched to RTL.
				if cx.LayoutDirection() == LayoutDirectionRightToLeft {
					return Div().ID("root").Child(Text("rtl-unmounted").ID("rtl"))
				}
				return Div().ID("root").Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			var preDirty bool
			h.do(func() {
				preDirty = h.w.views[root].dirty
				proxy.detached = true
				proxy.notifierCalls = 0
				proxy.lenCalls = 0
				h.w.handle.SetLayoutDirection(LayoutDirectionRightToLeft)
			})
			if preDirty {
				t.Fatal("precondition failed: root was already dirty before SetLayoutDirection")
			}
			h.Settle()
			noErrors(t, h)
			if proxy.notifierCalls != 0 || proxy.lenCalls != 0 {
				t.Fatalf("detached proxy called under SetLayoutDirection unmount: notifierCalls=%d lenCalls=%d",
					proxy.notifierCalls, proxy.lenCalls)
			}
			if got := truthFindNode(h, "root/rtl").text; got != "rtl-unmounted" {
				t.Fatalf("expected rtl-unmounted, got %q", got)
			}
			var remErr string
			h.do(func() {
				if len(h.w.forEaches) != 0 {
					remErr = fmt.Sprintf("forEaches retained after SetLayoutDirection unmount: %d", len(h.w.forEaches))
				}
			})
			if remErr != "" {
				t.Fatal(remErr)
			}
		})

		t.Run("DetachedInnerProxyUnderRemovedOuterSwitchRowZeroAdapterCalls", func(t *testing.T) {
			for _, passSwitch := range []bool{false, true} {
				name := "SamePassSwitch"
				if passSwitch {
					name = "CrossPassReuseWholeSwitch"
				}
				t.Run(name, func(t *testing.T) {
					outerA := newSyncedModel("OutA", "drop", "keep")
					outerB := newSyncedModel("OutB", "keep")
					innerDropModel := newSyncedModel("InDrop", "d0")
					outerProxy := &proxyRingModel{target: outerA}
					innerProxy := &guardedProxyModel{target: innerDropModel}
					var watchW Value[float32]
					var triggerVal Value[int]
					watchW.Set(10)
					triggerVal.Set(0)

					listView := newView(func(*Cx) Element {
						return Div().ID("list-host").Column().Child(
							ForEach[customRingItem](outerProxy, func(_ *Cx, it customRingItem) Element {
								if it.id == "drop" {
									return Div().ID("drop-box").Child(
										ForEach[customRingItem](innerProxy, func(_ *Cx, sub customRingItem) Element {
											return Text(sub.text).ID("sub-lbl")
										}).ID("inner-fe"),
									)
								}
								return Text(it.text).ID("lbl")
							}).ID("outer-fe"),
						)
					})
					watchView := newView(func(cx *Cx) Element {
						return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
							if passSwitch && sz.Width == 25 {
								innerProxy.detached = true
								innerProxy.notifierCalls = 0
								innerProxy.lenCalls = 0
								outerProxy.target = outerB
							}
						})
					})
					sibView := newView(func(cx *Cx) Element {
						return Text(fmt.Sprint(triggerVal.Get(cx))).ID("sib")
					})
					root := newView(func(cx *Cx) Element {
						return Div().ID("root").Column().Child(Embed(listView), Embed(watchView), Embed(sibView))
					})

					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					h.do(func() {
						if passSwitch {
							watchW.Set(25)
						} else {
							innerProxy.detached = true
							innerProxy.notifierCalls = 0
							innerProxy.lenCalls = 0
							outerProxy.target = outerB
							triggerVal.Set(1)
						}
					})
					h.Settle()
					noErrors(t, h)
					if calls := innerProxy.notifierCalls + innerProxy.lenCalls; calls != 0 {
						t.Fatalf("innerAdapterCallsAfterDetach = %d (notifier=%d len=%d), want 0",
							calls, innerProxy.notifierCalls, innerProxy.lenCalls)
					}
					if got := truthFindNode(h, "root/list-host/outer-fe/keep/lbl").text; got != "OutB:keep" {
						t.Fatalf("outer-switched surviving row text = %q, want OutB:keep", got)
					}
				})
			}
		})

		t.Run("DetachedInnerProxyUnderOuterModelRemoveZeroAdapterCalls", func(t *testing.T) {
			outerM := newSyncedModel("Out", "drop", "keep")
			innerModel := newSyncedModel("InDrop", "d0")
			innerProxy := &guardedProxyModel{target: innerModel}
			var sibVal Value[int]
			sibVal.Set(0)
			keepBuilds := 0

			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Embed(sibView),
					ForEach[customRingItem](outerM, func(cx *Cx, it customRingItem) Element {
						if it.id == "drop" {
							return Div().ID("drop-box").Child(
								ForEach[customRingItem](innerProxy, func(_ *Cx, sub customRingItem) Element {
									return Text(sub.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						}
						if it.id == "keep" && !cx.w.verifying() && !cx.w.rechecking {
							keepBuilds++
						}
						return Text(it.text).ID("lbl")
					}).ID("outer-fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			var dropCache, feCache *viewBuildCache
			var grabErr string
			h.do(func() {
				for _, s := range h.w.forEaches {
					if s.slotKey.scope == "root/outer-fe" {
						if dropEntry := s.committedByKey["drop"]; dropEntry != nil {
							dropCache = dropEntry.committedCache
						}
						feCache = s.committedBuilt.build
						break
					}
				}
				if dropCache == nil || feCache == nil {
					grabErr = "missing initial dropCache/feCache"
				}
			})
			if grabErr != "" {
				t.Fatal(grabErr)
			}

			keepBeforeRemove := keepBuilds
			h.do(func() {
				innerProxy.detached = true
				innerProxy.notifierCalls = 0
				innerProxy.lenCalls = 0
				outerM.items = outerM.items[1:]
				outerM.NotifyRemoved(0, 1)
			})
			h.Settle()
			noErrors(t, h)
			if calls := innerProxy.notifierCalls + innerProxy.lenCalls; calls != 0 {
				t.Fatalf("innerAdapterCallsAfterDetach = %d, want 0", calls)
			}
			if got := truthFindNode(h, "root/outer-fe/keep/lbl").text; got != "Out:keep" {
				t.Fatalf("surviving row = %q, want Out:keep", got)
			}
			var innerErr string
			h.do(func() {
				if !dropCache.stale {
					innerErr = "expected removed dropCache marked stale on splice commit"
					return
				}
				if slices.Contains(feCache.inner, dropCache) || len(feCache.inner) != 0 {
					innerErr = fmt.Sprintf("expected clean winning feCache.inner without retired dropCache, got %v", feCache.inner)
					return
				}
				if rc := h.w.views[root].build; rc == nil || len(rc.inner) != 0 {
					innerErr = "expected root build cache inner retracted clean after remove"
				}
			})
			if innerErr != "" {
				t.Fatal(innerErr)
			}
			if !h.w.verifyNotify && keepBuilds != keepBeforeRemove {
				t.Fatalf("kept row rebuilt unexpectedly on remove: %d -> %d", keepBeforeRemove, keepBuilds)
			}

			// Subsequent unrelated & structural updates must not re-consume dropCache or duplicate keep builds.
			h.do(func() { sibVal.Set(1) })
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/sib").text; got != "1" {
				t.Fatalf("sib update = %q, want 1", got)
			}
			h.do(func() {
				outerM.items = append(outerM.items, customRingItem{id: "n2", text: "Out:n2"})
				outerM.NotifyInserted(len(outerM.items)-1, 1)
			})
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && keepBuilds != keepBeforeRemove {
				t.Fatalf("kept row had unexpected/duplicate builds after subsequent updates: %d -> %d", keepBeforeRemove, keepBuilds)
			}
			if got := truthFindNode(h, "root/outer-fe/n2/lbl").text; got != "Out:n2" {
				t.Fatalf("inserted n2 = %q, want Out:n2", got)
			}
		})

		t.Run("OuterRowUpdateDetectsUnmarkedSiblingRowInnerSwitch", func(t *testing.T) {
			outerM := NewModel(func(it customRingItem) string { return it.id },
				customRingItem{id: "r0", text: "r0-init"},
				customRingItem{id: "r1", text: "r1-init"},
			)
			innerA := newSyncedModel("InA", "a0")
			innerB := newSyncedModel("InB", "b0", "b1")
			innerProxy := &proxyRingModel{target: innerA}
			r1OuterBuilds := 0

			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach(outerM, func(cx *Cx, it customRingItem) Element {
						if it.id == "r1" {
							if !cx.w.verifying() && !cx.w.rechecking {
								r1OuterBuilds++
							}
							return Div().ID("r1-wrap").Child(
								ForEach[customRingItem](innerProxy, func(_ *Cx, sub customRingItem) Element {
									return Text(sub.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						}
						return Text(it.text).ID("lbl")
					}).ID("outer-fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			if got := truthFindNode(h, "root/outer-fe/r1/r1-wrap/inner-fe/a0/sub-lbl").text; got != "InA:a0" {
				t.Fatalf("initial inner text = %q, want InA:a0", got)
			}

			r1Before := r1OuterBuilds
			h.do(func() {
				// Keep key "r0" stable and mutate text payload to hit forEachRowUpdates;
				// keep sibling r1 un-dirtied while silently switching innerProxy.
				outerM.Set(0, customRingItem{id: "r0", text: "r0-upd"})
				innerProxy.target = innerB
			})
			h.Settle()
			noErrors(t, h)

			if !h.w.verifyNotify && r1OuterBuilds != r1Before {
				t.Fatalf("kept outer row r1 Build re-ran unexpectedly (%d -> %d)", r1Before, r1OuterBuilds)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/lbl").text; got != "r0-upd" {
				t.Fatalf("updated row text = %q, want r0-upd", got)
			}
			if got := truthFindNode(h, "root/outer-fe/r1/r1-wrap/inner-fe/b1/sub-lbl").text; got != "InB:b1" {
				t.Fatalf("sibling row inner switch text = %q, want InB:b1", got)
			}
		})

		t.Run("OuterSpliceDetectsKeptRowInnerSwitchAndSkipsRemovedRow", func(t *testing.T) {
			outerM := NewModel(func(it string) string { return it }, "r0", "drop")
			innerKeepA := newSyncedModel("KeepA", "k0")
			innerKeepB := newSyncedModel("KeepB", "k0", "k1")
			innerKeepProxy := &proxyRingModel{target: innerKeepA}
			innerDropM := newSyncedModel("Drop", "d0")
			innerDropProxy := &guardedProxyModel{target: innerDropM}
			r0OuterBuilds := 0

			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					ForEach(outerM, func(cx *Cx, k string) Element {
						switch k {
						case "r0":
							if !cx.w.verifying() && !cx.w.rechecking {
								r0OuterBuilds++
							}
							return Div().ID("keep-box").Child(
								ForEach[customRingItem](innerKeepProxy, func(_ *Cx, it customRingItem) Element {
									return Text(it.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						case "drop":
							return Div().ID("drop-box").Child(
								ForEach[customRingItem](innerDropProxy, func(_ *Cx, it customRingItem) Element {
									return Text(it.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						default:
							return Text("new:" + k).ID("lbl")
						}
					}).ID("outer-fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			r0Before := r0OuterBuilds
			h.do(func() {
				innerKeepProxy.target = innerKeepB
				innerDropProxy.detached = true
				innerDropProxy.notifierCalls = 0
				innerDropProxy.lenCalls = 0
				outerM.Remove(1, 1)
				outerM.Insert(1, "added")
			})
			h.Settle()
			noErrors(t, h)

			if calls := innerDropProxy.notifierCalls + innerDropProxy.lenCalls; calls != 0 {
				t.Fatalf("removed row inner proxy accessed on splice: calls=%d", calls)
			}
			if !h.w.verifyNotify && r0OuterBuilds != r0Before {
				t.Fatalf("kept outer row r0 Build re-ran unexpectedly on splice (%d -> %d)", r0Before, r0OuterBuilds)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/keep-box/inner-fe/k1/sub-lbl").text; got != "KeepB:k1" {
				t.Fatalf("kept row inner switch text = %q, want KeepB:k1", got)
			}
			if got := truthFindNode(h, "root/outer-fe/added/lbl").text; got != "new:added" {
				t.Fatalf("added row = %q, want new:added", got)
			}
		})

		t.Run("OuterSpliceInnerSwitchThenSameRowValueUpdate", func(t *testing.T) {
			outerM := NewModel(func(it string) string { return it }, "r0", "drop")
			innerKeepA := newSyncedModel("KeepA", "k0")
			innerKeepB := newSyncedModel("KeepB", "k0", "k1")
			innerKeepProxy := &proxyRingModel{target: innerKeepA}
			innerDropM := newSyncedModel("Drop", "d0")
			innerDropProxy := &guardedProxyModel{target: innerDropM}
			var rowVal, innerBVal Value[string]
			rowVal.Set("rv0")
			innerBVal.Set("iv0")
			var sibVal Value[int]
			sibVal.Set(0)
			r0OuterBuilds := 0

			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Embed(sibView),
					ForEach(outerM, func(cx *Cx, k string) Element {
						switch k {
						case "r0":
							if !cx.w.verifying() && !cx.w.rechecking {
								r0OuterBuilds++
							}
							return Div().ID("keep-box").Column().Child(
								Text(rowVal.Get(cx)).ID("row-lbl"),
								ForEach[customRingItem](innerKeepProxy, func(icx *Cx, it customRingItem) Element {
									return Text(it.text + ":" + innerBVal.Get(icx)).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						case "drop":
							return Div().ID("drop-box").Child(
								ForEach[customRingItem](innerDropProxy, func(_ *Cx, it customRingItem) Element {
									return Text(it.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						default:
							return Text("new:" + k).ID("lbl")
						}
					}).ID("outer-fe"),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			var oldR0Cache, dropCache, feCache *viewBuildCache
			h.do(func() {
				for _, s := range h.w.forEaches {
					if s.slotKey.scope == "root/outer-fe" {
						if r0 := s.committedByKey["r0"]; r0 != nil {
							oldR0Cache = r0.committedCache
						}
						if dr := s.committedByKey["drop"]; dr != nil {
							dropCache = dr.committedCache
						}
						feCache = s.committedBuilt.build
						break
					}
				}
			})
			if oldR0Cache == nil || dropCache == nil || feCache == nil {
				t.Fatal("missing initial row/ForEach caches")
			}

			// 1) Outer splice removes "drop", inserts "added", and detects kept row r0 inner source switch.
			r0BeforeSplice := r0OuterBuilds
			h.do(func() {
				innerKeepProxy.target = innerKeepB
				innerDropProxy.detached = true
				innerDropProxy.notifierCalls = 0
				innerDropProxy.lenCalls = 0
				outerM.Remove(1, 1)
				outerM.Insert(1, "added")
			})
			h.Settle()
			noErrors(t, h)

			if calls := innerDropProxy.notifierCalls + innerDropProxy.lenCalls; calls != 0 {
				t.Fatalf("removed row inner proxy accessed on splice: calls=%d", calls)
			}
			if !h.w.verifyNotify && r0OuterBuilds != r0BeforeSplice {
				t.Fatalf("kept outer row r0 Build re-ran unexpectedly on splice (%d -> %d)", r0BeforeSplice, r0OuterBuilds)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/keep-box/inner-fe/k1/sub-lbl").text; got != "KeepB:k1:iv0" {
				t.Fatalf("kept row inner switch text = %q, want KeepB:k1:iv0", got)
			}
			var postSpliceErr string
			h.do(func() {
				if !oldR0Cache.stale || !dropCache.stale {
					postSpliceErr = fmt.Sprintf("expected superseded/removed row caches stale (oldR0=%v drop=%v)", oldR0Cache.stale, dropCache.stale)
					return
				}
				if feCache.stale || len(feCache.inner) != 0 {
					postSpliceErr = fmt.Sprintf("expected clean outer feCache after splice, got stale=%v inner=%v", feCache.stale, feCache.inner)
					return
				}
				if rc := h.w.views[root].build; rc == nil || len(rc.inner) != 0 {
					postSpliceErr = "expected root build cache inner retracted after splice"
				}
			})
			if postSpliceErr != "" {
				t.Fatal(postSpliceErr)
			}

			// 2) Immediately update business Value read by kept row r0: zero duplicate ID errors, single rebuild, intact inner B.
			r0BeforeVal := r0OuterBuilds
			h.do(func() { rowVal.Set("rv1") })
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && r0OuterBuilds != r0BeforeVal+1 {
				t.Fatalf("kept row r0 Value.Set rebuild count = %d, want %d (single rebuild)", r0OuterBuilds, r0BeforeVal+1)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/keep-box/row-lbl").text; got != "rv1" {
				t.Fatalf("updated row-lbl = %q, want rv1", got)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/keep-box/inner-fe/k1/sub-lbl").text; got != "KeepB:k1:iv0" {
				t.Fatalf("inner B lost content after row Value.Set: %q", got)
			}

			// Inner source B Value subscription remains active and isolated from outer row closure.
			r0BeforeInnerVal := r0OuterBuilds
			h.do(func() { innerBVal.Set("iv1") })
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && r0OuterBuilds != r0BeforeInnerVal {
				t.Fatalf("inner Value.Set rebuilt outer row r0 (%d -> %d)", r0BeforeInnerVal, r0OuterBuilds)
			}
			if got := truthFindNode(h, "root/outer-fe/r0/keep-box/inner-fe/k1/sub-lbl").text; got != "KeepB:k1:iv1" {
				t.Fatalf("inner Value.Set text = %q, want KeepB:k1:iv1", got)
			}

			// 3) Unrelated sibling update must never re-consume old caches or rebuild kept row r0.
			r0BeforeSib := r0OuterBuilds
			h.do(func() { sibVal.Set(42) })
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && r0OuterBuilds != r0BeforeSib {
				t.Fatalf("unrelated sibling update rebuilt kept row r0 (%d -> %d)", r0BeforeSib, r0OuterBuilds)
			}
			if got := truthFindNode(h, "root/sib").text; got != "42" {
				t.Fatalf("sib update = %q, want 42", got)
			}
			if len(feCache.inner) != 0 {
				t.Fatalf("expected feCache.inner to stay empty after unrelated update, got %v", feCache.inner)
			}
		})

		t.Run("AncestorRetractionPreservesSiblingInvalidation", func(t *testing.T) {
			// Direct exit-invariant & ancestor-retraction verification:
			// duplicate refs in outer/more, sibling preservation, and stale ancestor stop.
			winDirty := &viewBuildCache{stale: true}
			winClean := &viewBuildCache{}
			retired := &viewBuildCache{stale: true}
			sibDirty := &viewBuildCache{stale: true}
			grandParent := &viewBuildCache{stale: true}
			moreOuter := &viewBuildCache{outer: grandParent}
			parent := &viewBuildCache{outer: &viewBuildCache{}}
			fe := &viewBuildCache{
				views: []*viewBuildCache{winDirty, winClean},
				outer: parent,
				more:  []*viewBuildCache{moreOuter},
			}
			// Simulate duplicate notifications from addInner plus mixed stale/retired/clean items.
			fe.inner = []*viewBuildCache{retired, winDirty, winClean, winDirty}
			parent.inner = []*viewBuildCache{sibDirty, fe, fe}
			moreOuter.inner = []*viewBuildCache{fe, fe}
			grandParent.inner = []*viewBuildCache{moreOuter}
			parent.outer.inner = []*viewBuildCache{parent}

			fe.reconcileInner()
			if len(fe.inner) != 1 || fe.inner[0] != winDirty {
				t.Fatalf("reconcileInner with live dirty winning row = %v, want [%v]", fe.inner, winDirty)
			}
			if !slices.Contains(parent.inner, fe) || !slices.Contains(moreOuter.inner, fe) {
				t.Fatal("dirty ForEach retracted prematurely from parent/more")
			}

			winDirty.stale = false
			fe.reconcileInner()
			if len(fe.inner) != 0 {
				t.Fatalf("expected fe.inner empty after winning row cleaned, got %v", fe.inner)
			}
			if len(parent.inner) != 1 || parent.inner[0] != sibDirty {
				t.Fatalf("expected parent.inner to drop all fe refs and keep [sibDirty], got %v", parent.inner)
			}
			if len(parent.outer.inner) != 1 || parent.outer.inner[0] != parent {
				t.Fatalf("expected parent.outer to preserve [parent] when sibling dirty kept parent non-empty, got %v", parent.outer.inner)
			}
			if len(moreOuter.inner) != 0 {
				t.Fatalf("expected moreOuter.inner empty after duplicate fe removal, got %v", moreOuter.inner)
			}
			if !grandParent.stale || len(grandParent.inner) != 0 {
				t.Fatalf("expected stale ancestor grandParent to stay stale and drop empty child ref, got stale=%v inner=%v",
					grandParent.stale, grandParent.inner)
			}

			// End-to-end headless scenario: sibling Value update + ForEach splice/inner switch in shared view.
			outerM := NewModel(func(it string) string { return it }, "r0", "drop")
			innerKeepA := newSyncedModel("KA", "k0")
			innerKeepB := newSyncedModel("KB", "k0", "k1")
			innerKeepProxy := &proxyRingModel{target: innerKeepA}
			var sibVal Value[int]
			sibVal.Set(0)

			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib-b")
			})
			sharedView := newView(func(*Cx) Element {
				return Div().ID("shared").Child(
					ForEach(outerM, func(_ *Cx, k string) Element {
						if k == "r0" {
							return Div().ID("keep-box").Child(
								ForEach[customRingItem](innerKeepProxy, func(_ *Cx, it customRingItem) Element {
									return Text(it.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						}
						return Text(k).ID("lbl")
					}).ID("outer-fe"),
				)
			})
			wrapA := newView(func(*Cx) Element {
				return Div().ID("wrap-a").Child(Embed(sharedView))
			})
			wrapB := newView(func(*Cx) Element {
				return Div().ID("wrap-b").Column().Child(Embed(sibView), Embed(sharedView))
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(Embed(wrapA), Embed(wrapB))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				sibVal.Set(77)
				innerKeepProxy.target = innerKeepB
				outerM.Remove(1, 1)
				outerM.Insert(1, "added")
			})
			h.Settle()
			noErrors(t, h)
			if got := truthFindNode(h, "root/wrap-b/sib-b").text; got != "77" {
				t.Fatalf("sibling view text = %q, want 77 (sibling invalidation lost)", got)
			}
			if got := truthFindNode(h, "root/wrap-a/shared/outer-fe/r0/keep-box/inner-fe/k1/sub-lbl").text; got != "KB:k1" {
				t.Fatalf("shared outer splice/inner switch text = %q, want KB:k1", got)
			}
		})

		t.Run("RowUpdateIdentityGuardSkipsRetiredAndCollidesOnMismatch", func(t *testing.T) {
			t.Run("RetiredRemovedSkippedWithoutFallback", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0", "r1")
				var r0Val, r1Val Value[string]
				r0Val.Set("v0")
				r1Val.Set("keep1")
				r0Builds := 0

				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(m, func(cx *Cx, k string) Element {
							if k == "r0" {
								if !cx.w.verifying() && !cx.w.rechecking {
									r0Builds++
								}
								return Text(r0Val.Get(cx)).ID("lbl")
							}
							return Text(r1Val.Get(cx)).ID("lbl")
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				var dropCache *viewBuildCache
				var feSlot *forEachSlot
				h.do(func() {
					for _, s := range h.w.forEaches {
						if s.slotKey.scope == "root/fe" {
							feSlot = s
							dropCache = s.committedByKey["r1"].committedCache
							break
						}
					}
				})
				if feSlot == nil || dropCache == nil {
					t.Fatal("missing initial ForEach/r1 caches")
				}

				h.do(func() { m.Remove(1, 1) })
				h.Settle()
				noErrors(t, h)

				var rootBefore, feBefore *viewBuildCache
				var passBefore uint64
				h.do(func() {
					rootBefore = h.w.views[root].build
					feBefore = feSlot.committedBuilt.build
					passBefore = h.w.passSeq
				})
				r0BeforeSkip := r0Builds
				h.do(func() {
					r0Val.Set("v2")
					feBefore.inner = append([]*viewBuildCache{dropCache}, feBefore.inner...)
				})
				h.Settle()
				noErrors(t, h)
				if got := truthFindNode(h, "root/fe/r0/lbl").text; got != "v2" {
					t.Fatalf("after retired removed skip, r0 = %q, want v2", got)
				}
				if !h.w.verifyNotify && r0Builds != r0BeforeSkip+1 {
					t.Fatalf("retired removed cache caused extra/missing build on r0: %d -> %d", r0BeforeSkip, r0Builds)
				}
				var identityErr string
				h.do(func() {
					if h.w.views[root].build != rootBefore || feSlot.committedBuilt.build != feBefore {
						identityErr = "retired removed cache triggered unintended fallback cache replacement"
						return
					}
					if !h.w.verifyNotify && h.w.passSeq != passBefore+1 {
						identityErr = fmt.Sprintf("expected passSeq advance by 1, got %d -> %d", passBefore, h.w.passSeq)
						return
					}
					if len(feBefore.inner) != 0 {
						identityErr = fmt.Sprintf("expected feCache.inner clean, got %v", feBefore.inner)
					}
				})
				if identityErr != "" {
					t.Fatal(identityErr)
				}
			})

			t.Run("SupersededCacheSkippedWithoutFallback", func(t *testing.T) {
				m := NewModel(func(it string) string { return it }, "r0")
				var r0Val Value[string]
				r0Val.Set("v0")
				r0Builds := 0

				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(m, func(cx *Cx, _ string) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								r0Builds++
							}
							return Text(r0Val.Get(cx)).ID("lbl")
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				var oldR0Cache *viewBuildCache
				var feSlot *forEachSlot
				h.do(func() {
					for _, s := range h.w.forEaches {
						if s.slotKey.scope == "root/fe" {
							feSlot = s
							oldR0Cache = s.committedByKey["r0"].committedCache
							break
						}
					}
				})
				if feSlot == nil || oldR0Cache == nil {
					t.Fatal("missing initial r0 cache")
				}

				h.do(func() { r0Val.Set("v1") })
				h.Settle()
				noErrors(t, h)

				var rootBefore, feBefore *viewBuildCache
				var passBefore uint64
				h.do(func() {
					rootBefore = h.w.views[root].build
					feBefore = feSlot.committedBuilt.build
					passBefore = h.w.passSeq
				})
				r0BeforeSkip := r0Builds
				h.do(func() {
					r0Val.Set("v2")
					feBefore.inner = append([]*viewBuildCache{oldR0Cache}, feBefore.inner...)
				})
				h.Settle()
				noErrors(t, h)
				if got := truthFindNode(h, "root/fe/r0/lbl").text; got != "v2" {
					t.Fatalf("after superseded skip, r0 = %q, want v2", got)
				}
				if !h.w.verifyNotify && r0Builds != r0BeforeSkip+1 {
					t.Fatalf("superseded cache caused extra/missing build on r0: %d -> %d", r0BeforeSkip, r0Builds)
				}
				var identityErr string
				h.do(func() {
					if h.w.views[root].build != rootBefore || feSlot.committedBuilt.build != feBefore {
						identityErr = "superseded cache triggered unintended fallback cache replacement"
						return
					}
					if !h.w.verifyNotify && h.w.passSeq != passBefore+1 {
						identityErr = fmt.Sprintf("expected passSeq advance by 1, got %d -> %d", passBefore, h.w.passSeq)
						return
					}
					if len(feBefore.inner) != 0 {
						identityErr = fmt.Sprintf("expected feCache.inner clean, got %v", feBefore.inner)
					}
				})
				if identityErr != "" {
					t.Fatal(identityErr)
				}
			})

			t.Run("WinningMappingContradictionFallsBackViaCollision", func(t *testing.T) {
				if verify {
					t.Skip("whitebox cache contradiction bypasses pre-pass verify check")
				}
				m := NewModel(func(it string) string { return it }, "r0")
				var r0Val Value[string]
				r0Val.Set("v0")
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(m, func(cx *Cx, _ string) Element {
							return Text(r0Val.Get(cx)).ID("lbl")
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: false})
				defer h.Close()
				noErrors(t, h)

				var feSlot *forEachSlot
				var oldRootBuild *viewBuildCache
				var mismatchErr string
				h.do(func() {
					for _, s := range h.w.forEaches {
						if s.slotKey.scope == "root/fe" {
							feSlot = s
							break
						}
					}
					re := h.w.views[root]
					oldRootBuild = re.build
					r0Entry := feSlot.committedByKey["r0"]
					r0Val.Set("v3")
					cur := re.comps[r0Entry.comp]
					cur.build = &viewBuildCache{}
					re.comps[r0Entry.comp] = cur
					if !slices.Contains(feSlot.committedBuilt.build.inner, r0Entry.committedCache) {
						mismatchErr = "missing active r0 cache in feCache.inner before collision check"
					}
				})
				if mismatchErr != "" {
					t.Fatal(mismatchErr)
				}
				h.Settle()
				noErrors(t, h)
				if got := truthFindNode(h, "root/fe/r0/lbl").text; got != "v3" {
					t.Fatalf("collision fallback lost dirty row update: got %q, want v3", got)
				}
				var healed, rootFallback bool
				h.do(func() {
					re := h.w.views[root]
					r0Entry := feSlot.committedByKey["r0"]
					healed = re.comps[r0Entry.comp].build == r0Entry.committedCache
					rootFallback = re.build != nil && re.build != oldRootBuild
				})
				if !healed || !rootFallback {
					t.Fatalf("expected collision fallback to rebuild root and heal mapping (healed=%v rootFallback=%v)", healed, rootFallback)
				}
			})
		})

		t.Run("OuterAndInnerSimultaneousSwitchPartialKeyOverlapSkipsRemovedAndRebuildsKept", func(t *testing.T) {
			outerA := newSyncedModel("OutA", "k0", "k1")
			outerB := newSyncedModel("OutB", "k0", "k2")
			innerKeepA := newSyncedModel("IK_A", "i0")
			innerKeepB := newSyncedModel("IK_B", "i0", "i1")
			innerDropM := newSyncedModel("IDrop", "d0")

			outerProxy := &proxyRingModel{target: outerA}
			innerKeepProxy := &proxyRingModel{target: innerKeepA}
			innerDropProxy := &guardedProxyModel{target: innerDropM}
			var watchW Value[float32]
			watchW.Set(10)
			switched := false

			listView := newView(func(*Cx) Element {
				return Div().ID("list-host").Column().Child(
					ForEach[customRingItem](outerProxy, func(_ *Cx, it customRingItem) Element {
						switch it.id {
						case "k0":
							return Div().ID("k0-box").Child(
								ForEach[customRingItem](innerKeepProxy, func(_ *Cx, sub customRingItem) Element {
									return Text(sub.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						case "k1":
							return Div().ID("k1-box").Child(
								ForEach[customRingItem](innerDropProxy, func(_ *Cx, sub customRingItem) Element {
									return Text(sub.text).ID("sub-lbl")
								}).ID("inner-fe"),
							)
						default:
							return Text(it.text).ID("lbl")
						}
					}).ID("outer-fe"),
				)
			})
			watchView := newView(func(cx *Cx) Element {
				return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width == 25 && !switched {
						switched = true
						innerDropProxy.detached = true
						innerDropProxy.notifierCalls = 0
						innerDropProxy.lenCalls = 0
						outerProxy.target = outerB
						innerKeepProxy.target = innerKeepB
						cx.w.invalidate(listView)
					}
				})
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(Embed(listView), Embed(watchView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				// Pass 1 exercises real NotifyInserted (making outer slot stagedSpliced=true),
				// then watchView.OnSizeChange switches both outerProxy and innerKeepProxy for Pass 2.
				outerA.items = append(outerA.items, customRingItem{id: "ins", text: "OutA:ins"})
				outerA.NotifyInserted(len(outerA.items)-1, 1)
				watchW.Set(25)
			})
			h.Settle()
			noErrors(t, h)

			if !switched {
				t.Fatal("expected Pass 1 OnSizeChange switch to execute")
			}
			if calls := innerDropProxy.notifierCalls + innerDropProxy.lenCalls; calls != 0 {
				t.Fatalf("deleted row inner proxy accessed: calls=%d", calls)
			}
			if got := truthFindNode(h, "root/list-host/outer-fe/k0/k0-box/inner-fe/i1/sub-lbl").text; got != "IK_B:i1" {
				t.Fatalf("kept overlap k0 inner = %q, want IK_B:i1", got)
			}
			if got := truthFindNode(h, "root/list-host/outer-fe/k2/lbl").text; got != "OutB:k2" {
				t.Fatalf("new key k2 = %q, want OutB:k2", got)
			}
		})

		t.Run("NoCacheRecoveryWithSiblingForEachZeroOwnerRenderAndSiblingBuilds", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			sibM := NewModel(func(it string) string { return it }, "s0", "s1")
			proxy := &proxyRingModel{target: modelA}
			ownerRenders := 0
			sibRowBuilds := 0
			failComp := false
			faultComp := &forEachTruthFaultComp{fail: &failComp}

			ownerView := newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					ownerRenders++
				}
				return Div().ID("owner-host").Column().Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe-a"),
					ForEach(sibM, func(cx *Cx, k string) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							sibRowBuilds++
						}
						return Text("sib:" + k).ID("lbl")
					}).ID("fe-b"),
				)
			})
			faultView := newView(func(*Cx) Element {
				return Div().ID("fault-wrap").Child(faultComp)
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(Embed(ownerView), Embed(faultView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			var (
				ownerOut0     uint64
				ownerRenders0 int
				sibBuilds0    int
			)
			h.do(func() {
				ownerOut0 = h.w.views[ownerView].output
				ownerRenders0 = ownerRenders
				sibBuilds0 = sibRowBuilds
			})

			// Failed frame clears ownerView.build (and component builds).
			errCursor := len(h.Errors())
			failComp = true
			h.do(func() { h.w.invalidate(faultView) })
			h.Settle()
			if newErrs := h.Errors()[errCursor:]; len(newErrs) != 1 || newErrs[0].Error() != "ui: panic while building frame: boom verify" {
				t.Fatalf("expected fault panic, got %v", newErrs)
			}
			errCursor += 1

			var buildErr string
			h.do(func() {
				if h.w.views[ownerView].build != nil {
					buildErr = "expected resetBuildCaches to clear ownerView.build"
				}
			})
			if buildErr != "" {
				t.Fatal(buildErr)
			}

			// Switch fe-a proxy to modelB while recovering faultView ONLY (ownerView cache is nil):
			// Must NOT mark ownerView dirty, must keep ownerOut0 & zero extra ownerRender / sibling row builds!
			h.do(func() {
				failComp = false
				proxy.target = modelB
				h.w.invalidate(faultView)
			})
			h.Settle()
			if recErrs := h.Errors()[errCursor:]; len(recErrs) != 0 {
				t.Fatalf("sibling recovery error: %v", recErrs)
			}
			if !h.w.verifyNotify && ownerRenders != ownerRenders0 {
				t.Fatalf("ownerView re-rendered unexpectedly (%d -> %d)", ownerRenders0, ownerRenders)
			}
			if !h.w.verifyNotify && sibRowBuilds != sibBuilds0 {
				t.Fatalf("sibling ForEach rows rebuilt unexpectedly (%d -> %d)", sibBuilds0, sibRowBuilds)
			}
			var outErr string
			h.do(func() {
				if got := h.w.views[ownerView].output; got != ownerOut0 {
					outErr = fmt.Sprintf("ownerView output changed: %d -> %d", ownerOut0, got)
				}
			})
			if outErr != "" {
				t.Fatal(outErr)
			}
			if got := truthFindNode(h, "root/owner-host/fe-a/k0/lbl").text; got != "B:k0" {
				t.Fatalf("fe-a text = %q, want B:k0", got)
			}
			if got := truthFindNode(h, "root/owner-host/fe-b/s0/lbl").text; got != "sib:s0" {
				t.Fatalf("sibling fe-b text = %q, want sib:s0", got)
			}
		})

		t.Run("SilentSwitchBetweenFramesTriggeredByUnrelatedUpdate", func(t *testing.T) {
			modelA := newSyncedModel("A")
			modelB := newSyncedModel("B")
			proxy := &proxyRingModel{target: modelA}
			var sibVal Value[int]
			sibVal.Set(0)
			listRenders := 0

			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
			})
			listView := newView(func(cx *Cx) Element {
				if !cx.w.verifying() && !cx.w.rechecking {
					listRenders++
				}
				return Div().ID("list-host").Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(Embed(sibView), Embed(listView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			renders0 := listRenders

			// Silently switch proxy between frames while unrelated sibView triggers a new frame
			// via root's rebuildPath -> pathTodo must detect listView's switch and update to B.
			h.do(func() {
				proxy.target = modelB
				sibVal.Set(1)
			})
			h.Settle()
			noErrors(t, h)
			if !h.w.verifyNotify && listRenders != renders0 {
				t.Fatalf("listView unexpectedly re-rendered (%d -> %d)", renders0, listRenders)
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "B:k0" {
				t.Fatalf("silent-switched k0 = %q, want B:k0", got)
			}
			if got := truthFindNode(h, "root/sib").text; got != "1" {
				t.Fatalf("sib text = %q, want 1", got)
			}
		})

		t.Run("LiveModelNotifierPanicNotSwallowedAndRecovers", func(t *testing.T) {
			modelA := newSyncedModel("A")
			proxy := &guardedProxyModel{target: modelA}
			var sibVal, rootBump Value[int]
			sibVal.Set(0)
			rootBump.Set(0)

			listView := newView(func(*Cx) Element {
				return Div().ID("list-host").Child(
					ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
						return Text(it.text).ID("lbl")
					}).ID("fe"),
				)
			})
			sibView := newView(func(cx *Cx) Element {
				return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
			})
			root := newView(func(cx *Cx) Element {
				_ = rootBump.Get(cx)
				return Div().ID("root").Column().Child(Embed(sibView), Embed(listView))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			// 1) Notifier panic during pathTodo kept-sibling check must surface cleanly.
			errCursor := len(h.Errors())
			h.do(func() {
				proxy.notifierCalls = 0
				proxy.panicMsg = "boom broken notifier path"
				sibVal.Set(1)
			})
			h.Settle()
			errs := h.Errors()[errCursor:]
			if len(errs) != 1 || errs[0].Error() != "ui: panic while building frame: boom broken notifier path" {
				t.Fatalf("path check swallowed or altered panic: %v", errs)
			}
			if proxy.notifierCalls == 0 {
				t.Fatal("step 1 did not probe notifier along path check")
			}
			errCursor += len(errs)

			// 2) Disarm and restore clean committed caches so reuseView (listView.build != nil) is live again.
			h.do(func() {
				proxy.panicMsg = ""
				h.w.markDirty()
			})
			h.Settle()
			if rec1Errs := h.Errors()[errCursor:]; len(rec1Errs) != 0 {
				t.Fatalf("cache restore failed: %v", rec1Errs)
			}
			var buildReady bool
			h.do(func() {
				le := h.w.views[listView]
				re := h.w.views[root]
				buildReady = le != nil && le.build != nil && re != nil && re.build != nil
			})
			if !buildReady {
				t.Fatal("expected warm listView/root build caches before reuseView check")
			}

			// 3) Trigger root rebuild while listView cache is warm -> reuseView checks notifier and panics cleanly.
			h.do(func() {
				proxy.notifierCalls = 0
				proxy.panicMsg = "boom broken notifier whole"
				rootBump.Set(1)
			})
			h.Settle()
			errs = h.Errors()[errCursor:]
			if len(errs) != 1 || errs[0].Error() != "ui: panic while building frame: boom broken notifier whole" {
				t.Fatalf("whole check swallowed or altered panic: %v", errs)
			}
			if proxy.notifierCalls == 0 {
				t.Fatal("step 3 did not probe notifier during reuseView")
			}
			errCursor += len(errs)

			// 4) Disarm panic and verify clean recovery (including subsequent incremental frame convergence).
			h.do(func() {
				proxy.panicMsg = ""
				h.w.markDirty()
			})
			h.Settle()
			if recErrs := h.Errors()[errCursor:]; len(recErrs) != 0 {
				t.Fatalf("recovery failed: %v", recErrs)
			}
			if got := truthFindNode(h, "root/list-host/fe/k0/lbl").text; got != "A:k0" {
				t.Fatalf("recovered text = %q, want A:k0", got)
			}
			if got := truthFindNode(h, "root/sib").text; got != "1" {
				t.Fatalf("recovered sib = %q, want 1", got)
			}
		})
	})
}

func TestForEachTenThousandFlatListZeroPerRowNotifierProbes(t *testing.T) {
	const count = 10000
	items := make([]customRingItem, count)
	for i := range count {
		items[i] = customRingItem{id: fmt.Sprint("r", i), text: fmt.Sprint("row ", i)}
	}
	m := NewModel(func(it customRingItem) string { return it.id }, items...)
	proxy := &guardedProxyModel{target: m}
	rowBuilds := 0
	var sibVal Value[int]
	sibVal.Set(0)

	sibView := newView(func(cx *Cx) Element {
		return Text(fmt.Sprint(sibVal.Get(cx))).ID("sib")
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Div().ID("btn").Size(24).Background(RGB(0x222222)).HoverStyle(func(s *Style) { s.Background(RGB(0xaaaaaa)) }),
			Embed(sibView),
			ForEach[customRingItem](proxy, func(_ *Cx, it customRingItem) Element {
				rowBuilds++
				return Text(it.text).ID("lbl")
			}).ID("fe"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300})
	defer h.Close()
	noErrors(t, h)

	// 1) Kept sibling check during parent pathTodo must skip flat 10k ForEach rows in O(1).
	proxy.notifierCalls = 0
	rowBuilds = 0
	h.do(func() { sibVal.Set(1) })
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && (proxy.notifierCalls > 4 || rowBuilds != 0) {
		t.Fatalf("pathTodo kept flat 10k ForEach probed too often or rebuilt rows: probes=%d builds=%d",
			proxy.notifierCalls, rowBuilds)
	}

	// 2) Single row update must build only 1 row with O(1) notifier probes.
	proxy.notifierCalls = 0
	rowBuilds = 0
	h.do(func() { m.Set(5, customRingItem{id: "r5", text: "row 5 updated"}) })
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && (proxy.notifierCalls > 8 || rowBuilds != 1) {
		t.Fatalf("single row update on 10k flat ForEach: probes=%d builds=%d (want <=8, 1)",
			proxy.notifierCalls, rowBuilds)
	}

	// 3) Splice insert must build only 1 inserted row with O(1) notifier probes.
	proxy.notifierCalls = 0
	rowBuilds = 0
	h.do(func() { m.Insert(0, customRingItem{id: "ins0", text: "inserted"}) })
	h.Settle()
	noErrors(t, h)
	if !h.w.verifyNotify && (proxy.notifierCalls > 8 || rowBuilds != 1) {
		t.Fatalf("splice insert on 10k flat ForEach: probes=%d builds=%d (want <=8, 1)",
			proxy.notifierCalls, rowBuilds)
	}

	// 4) Hover repaint must incur zero production model probes (and 1 outer check under verifyIncremental), with zero row builds.
	proxy.notifierCalls = 0
	rowBuilds = 0
	if err := h.Hover("root/btn"); err != nil {
		t.Fatal(err)
	}
	assertStateRepaint(t, h, true)
	wantRepaintProbes := 0
	if h.w.verifyIncremental {
		wantRepaintProbes = 1
	}
	if proxy.notifierCalls != wantRepaintProbes || rowBuilds != 0 {
		t.Fatalf("repaint touched ForEach model or rows: probes=%d (want %d) builds=%d",
			proxy.notifierCalls, wantRepaintProbes, rowBuilds)
	}
}

type freshLenPanicModel struct {
	ModelNotifier
	items      []forEachTruthRowItem
	panicOnLen bool
}

func (m *freshLenPanicModel) Len() int {
	if m.panicOnLen {
		panic("boom fresh foreach Len")
	}
	return len(m.items)
}
func (m *freshLenPanicModel) Key(i int) string               { return m.items[i].key }
func (m *freshLenPanicModel) Item(i int) forEachTruthRowItem { return m.items[i] }

type freshLenHostComp struct {
	ComponentBase
	showFE *Value[bool]
	ver    *Value[int]
	sibVal *Value[int]
	sib    *truthTrackedComp
	model  *freshLenPanicModel
}

func (c *freshLenHostComp) Build(cx *Cx) Element {
	_ = c.ver.Get(cx)
	show := c.showFE.Get(cx)
	body := Div().ID("host-body").Column().Child(c.sib)
	if show {
		body.Child(ForEach[forEachTruthRowItem](c.model, func(_ *Cx, it forEachTruthRowItem) Element {
			return Text(it.text).ID("lbl")
		}).ID("fresh-fe"))
	}
	return body
}

func TestForEachFreshLenPanicLeavesNoComponentOwnership(t *testing.T) {
	var showFE Value[bool]
	var ver, sibVal Value[int]
	showFE.Set(false)
	ver.Set(0)
	sibVal.Set(1)

	m := &freshLenPanicModel{
		items: []forEachTruthRowItem{{key: "r0", text: "zero"}, {key: "r1", text: "one"}},
	}
	sibBuilds := 0
	sib := &truthTrackedComp{val: &sibVal, builds: &sibBuilds}
	host := &freshLenHostComp{
		showFE: &showFE,
		ver:    &ver,
		sibVal: &sibVal,
		sib:    sib,
		model:  m,
	}
	root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(host)
	})}

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if got := truthFindNode(h, "tracked-comp-text").text; got != "comp:1" {
		t.Fatalf("initial sib text = %q, want comp:1", got)
	}

	assertNoOrphanSlot := func(stage string) {
		t.Helper()
		var checkErr string
		h.do(func() {
			e := h.w.views[root]
			if len(h.w.forEaches) != 0 || len(h.w.stagedForEaches) != 0 {
				checkErr = fmt.Sprintf("%s: leaked forEaches=%d staged=%d", stage, len(h.w.forEaches), len(h.w.stagedForEaches))
				return
			}
			for c := range e.comps {
				if _, ok := c.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in e.comps", stage)
					return
				}
			}
			for c := range h.w.managedComponents[e] {
				if _, ok := c.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in managedComponents", stage)
					return
				}
			}
			for _, grp := range h.w.dynamicComponents {
				for use := range grp {
					if _, ok := use.component.(*forEachSlot); ok {
						checkErr = fmt.Sprintf("%s: leaked *forEachSlot in dynamicComponents", stage)
						return
					}
				}
			}
			for _, use := range h.w.newComponents {
				if _, ok := use.component.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in newComponents", stage)
					return
				}
			}
			for k := range h.w.values.readers {
				if _, ok := k.target.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in values.readers", stage)
					return
				}
			}
			for k := range h.w.values.rows {
				if _, ok := k.target.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in values.rows", stage)
					return
				}
			}
			for ko := range h.w.keyedUses {
				if _, ok := ko.component.(*forEachSlot); ok {
					checkErr = fmt.Sprintf("%s: leaked *forEachSlot in keyedUses", stage)
					return
				}
			}
			// Every *forEachSlot recorded in componentChildren[e] must exist in e.comps with matching parentOutput.
			for groupOut, grp := range h.w.componentChildren[e] {
				for child := range grp {
					if _, isFE := child.(*forEachSlot); isFE {
						rc, ok := e.comps[child]
						if !ok || rc.parentOutput != groupOut {
							checkErr = fmt.Sprintf("%s: orphan *forEachSlot in componentChildren group=%d (inComps=%v, parentOut=%d)", stage, groupOut, ok, rc.parentOutput)
							return
						}
					}
				}
			}
			if _, ok := e.comps[sib]; !ok || valueSubscriberCount(&sibVal.source) != 1 {
				checkErr = fmt.Sprintf("%s: committed sibling affected: inComps=%v subs=%d", stage, ok, valueSubscriberCount(&sibVal.source))
				return
			}
		})
		if checkErr != "" {
			t.Fatal(checkErr)
		}
	}

	// Trigger two consecutive Len() panics while creating the ForEach slot for the first time.
	for attempt := 1; attempt <= 2; attempt++ {
		h.do(func() {
			m.panicOnLen = true
			showFE.Set(true)
			ver.Set(attempt)
		})
		h.Settle()
		errs := h.Errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "boom fresh foreach Len") {
			t.Fatalf("attempt %d: expected single boom fresh foreach Len error, got %v", attempt, errs)
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()
		assertNoOrphanSlot(fmt.Sprintf("attempt_%d", attempt))
	}

	// Recover cleanly with ForEach active, then remove ForEach and confirm ownership cleanup.
	h.do(func() {
		m.panicOnLen = false
		ver.Set(3)
	})
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/host-body/fresh-fe/r1/lbl").text; got != "one" {
		t.Fatalf("recovered ForEach r1 = %q, want one", got)
	}

	h.do(func() {
		showFE.Set(false)
		ver.Set(4)
	})
	h.Settle()
	noErrors(t, h)
	assertNoOrphanSlot("after_remove")
}

func TestForEachCustomNotifierResetAndOverflowRecoveryWithVerifyIncremental(t *testing.T) {
	cm := &customTestModel{items: []customRingItem{
		{id: "r0", text: "init0"},
		{id: "r1", text: "init1"},
	}}
	fail := false
	listRenders := 0
	faultView := newView(func(cx *Cx) Element {
		if fail {
			return Canvas(func(*Painter) { panic("boom sibling before notifier recovery") }).Size(10)
		}
		return Div().ID("fault-ok").Size(10)
	})
	listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
		listRenders++
		return Div().ID("list-col").Column().Child(
			ForEach[customRingItem](cm, func(_ *Cx, it customRingItem) Element {
				return Text(it.text).ID("lbl")
			}).ID("fe"),
		)
	})}
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Embed(listView), Embed(faultView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	renders0 := listRenders
	var listOut0 uint64
	h.do(func() { listOut0 = h.w.views[listView].output })

	// 1) Sibling failure clears build caches; same recovery batch invokes NotifyReset() while listView Render stays unchanged.
	h.do(func() {
		fail = true
		h.w.invalidate(faultView)
	})
	h.Settle()
	if len(h.Errors()) == 0 {
		t.Fatal("expected sibling failure before NotifyReset recovery")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	h.do(func() {
		fail = false
		cm.items[0] = customRingItem{id: "r0", text: "after-reset"}
		cm.NotifyReset()
		h.w.invalidate(faultView)
	})
	h.Settle()
	noErrors(t, h)

	if !h.w.verifyNotify && listRenders != renders0 {
		t.Fatalf("listView unexpectedly re-rendered (%d -> %d)", renders0, listRenders)
	}
	h.do(func() {
		if got := h.w.views[listView].output; got != listOut0 {
			t.Fatalf("listView output changed: %d -> %d", listOut0, got)
		}
	})
	if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "after-reset" {
		t.Fatalf("NotifyReset recovery text = %q, want after-reset", got)
	}

	// 2) Sibling failure clears build caches; same recovery batch emits >256 deltas (ring overflow) without outer Render.
	h.do(func() {
		fail = true
		h.w.invalidate(faultView)
	})
	h.Settle()
	if len(h.Errors()) == 0 {
		t.Fatal("expected sibling failure before overflow recovery")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	h.do(func() {
		fail = false
		for i := range 270 {
			cm.items = append(cm.items, customRingItem{id: fmt.Sprintf("x%d", i), text: "tmp"})
			cm.NotifyInserted(len(cm.items)-1, 1)
			cm.items = cm.items[:len(cm.items)-1]
			cm.NotifyRemoved(len(cm.items), 1)
		}
		cm.items[0] = customRingItem{id: "r0", text: "after-overflow"}
		cm.NotifyRemoved(0, 1)
		cm.NotifyInserted(0, 1)
		h.w.invalidate(faultView)
	})
	h.Settle()
	noErrors(t, h)

	if !h.w.verifyNotify && listRenders != renders0 {
		t.Fatalf("listView unexpectedly re-rendered during overflow recovery (%d -> %d)", renders0, listRenders)
	}
	// 3) Matrix covering Reset and delta-ring Overflow recovery with multi-pass layout (pass1 -> pass2).
	type interPassOp int
	const (
		interPassNone interPassOp = iota
		interPassInsert
		interPassReplaceSameKey
		interPassResetAgain
		interPassNotifyChanged
	)
	matrix := []struct {
		name     string
		overflow bool
		op       interPassOp
	}{
		{name: "Reset_then_None", overflow: false, op: interPassNone},
		{name: "Overflow_then_None", overflow: true, op: interPassNone},
		{name: "Reset_then_Insert", overflow: false, op: interPassInsert},
		{name: "Overflow_then_ReplaceSameKey", overflow: true, op: interPassReplaceSameKey},
		{name: "Reset_then_ResetAgain", overflow: false, op: interPassResetAgain},
		{name: "Overflow_then_NotifyChanged", overflow: true, op: interPassNotifyChanged},
	}
	for _, tc := range matrix {
		t.Run(tc.name, func(t *testing.T) {
			eachVerifyMode(t, func(t *testing.T, verify bool) {
				cm := &customTestModel{items: []customRingItem{
					{id: "r0", text: "init0"},
					{id: "r1", text: "init1"},
					{id: "r2", text: "init2"},
				}}
				fail := false
				var watchW Value[float32]
				watchW.Set(10)
				listRenders := 0
				rowBuilds := map[string]int{}
				var (
					watchCalls      int
					pass1Seq        uint64
					pass1Not        *ModelNotifier
					pass1Entries    map[string]*forEachRowEntry
					pass1Builds     map[string]int
					committedBefore uint64
				)

				listView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					listRenders++
					return Div().ID("list-col").Column().Child(
						Sheet("guard-sheet").Open(false),
						ForEach[customRingItem](cm, func(cx *Cx, it customRingItem) Element {
							if !cx.w.verifying() {
								rowBuilds[it.id]++
							}
							return Text(it.text).ID("lbl")
						}).ID("fe"),
					)
				})}
				var slot *forEachSlot
				watchView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					return Div().ID("watch").Width(watchW.Get(cx)).Height(10).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 25 {
							watchCalls++
							if slot != nil {
								pass1Seq = slot.stagedSeq
								pass1Not = slot.stagedNotifier
								pass1Entries = maps.Clone(slot.stagedByKey)
							}
							pass1Builds = maps.Clone(rowBuilds)
							switch tc.op {
							case interPassNone:
							case interPassInsert:
								cm.items = append(cm.items, customRingItem{id: "r3", text: "p2-r3"})
								cm.NotifyInserted(len(cm.items)-1, 1)
							case interPassReplaceSameKey:
								cm.NotifyRemoved(1, 1)
								cm.items[1] = customRingItem{id: "r1", text: "p2-r1-new"}
								cm.NotifyInserted(1, 1)
							case interPassResetAgain:
								cm.items[0].text = "p2-r0-reset"
								cm.NotifyReset()
							case interPassNotifyChanged:
								cm.items[1].text = "p2-r1-dirty"
								cm.NotifyChanged("r1")
							}
						}
					})
				})}
				faultView := newView(func(cx *Cx) Element {
					if fail {
						return Canvas(func(*Painter) { panic("boom sibling before matrix recovery") }).Size(10)
					}
					return Div().ID("fault-ok").Size(10)
				})
				root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Child(Embed(listView), Embed(watchView), Embed(faultView))
				})}

				h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				var listOut0 uint64
				renders0 := listRenders
				h.do(func() {
					listOut0 = h.w.views[listView].output
					for _, s := range h.w.forEaches {
						slot = s
					}
					committedBefore = slot.committedSeq
				})

				// Sibling failure resets regenerable build caches before the recovery frame.
				h.do(func() {
					fail = true
					h.w.invalidate(faultView)
				})
				h.Settle()
				if len(h.Errors()) == 0 {
					t.Fatal("expected sibling failure")
				}
				h.mu.Lock()
				h.errs = nil
				h.mu.Unlock()

				h.do(func() {
					fail = false
					if tc.overflow {
						for i := range 270 {
							cm.items = append(cm.items, customRingItem{id: fmt.Sprintf("x%d", i), text: "tmp"})
							cm.NotifyInserted(len(cm.items)-1, 1)
							cm.items = cm.items[:len(cm.items)-1]
							cm.NotifyRemoved(len(cm.items), 1)
						}
						cm.items[0] = customRingItem{id: "r0", text: "p1-r0"}
						cm.NotifyRemoved(0, 1)
						cm.NotifyInserted(0, 1)
						if committedBefore >= cm.logStart {
							t.Fatalf("expected overflow precondition committedSeq (%d) < logStart (%d)", committedBefore, cm.logStart)
						}
					} else {
						cm.items[0] = customRingItem{id: "r0", text: "p1-r0"}
						cm.NotifyReset()
					}
					watchW.Set(25)
					h.w.invalidate(faultView)
				})
				h.Settle()
				noErrors(t, h)

				if watchCalls != 1 {
					t.Fatalf("watchCalls = %d, want 1", watchCalls)
				}
				if !h.w.verifyNotify && listRenders != renders0 {
					t.Fatalf("listView unexpectedly re-rendered (%d -> %d)", renders0, listRenders)
				}
				h.do(func() {
					if got := h.w.views[listView].output; got != listOut0 {
						t.Fatalf("listView owner output changed: %d -> %d", listOut0, got)
					}
					if pass1Not != &cm.ModelNotifier || slot.committedNotifier != &cm.ModelNotifier || pass1Seq == 0 {
						t.Fatalf("unexpected pass1/committed notifier or seq: p1Not=%p commNot=%p p1Seq=%d",
							pass1Not, slot.committedNotifier, pass1Seq)
					}
					switch tc.op {
					case interPassNone:
						if !h.w.verifyNotify && !maps.Equal(rowBuilds, pass1Builds) {
							t.Fatalf("unexpected extra pass2 builds on %s: pass1=%v final=%v", tc.name, pass1Builds, rowBuilds)
						}
						for k, p1Entry := range pass1Entries {
							if slot.committedByKey[k] != p1Entry {
								t.Fatalf("row %s entry changed between pass1 and commit: %p -> %p", k, p1Entry, slot.committedByKey[k])
							}
						}
					case interPassInsert:
						if !h.w.verifyNotify {
							for _, k := range []string{"r0", "r1", "r2"} {
								if rowBuilds[k] != pass1Builds[k] {
									t.Fatalf("existing row %s rebuilt on Insert: %d -> %d", k, pass1Builds[k], rowBuilds[k])
								}
							}
							if rowBuilds["r3"] != pass1Builds["r3"]+1 {
								t.Fatalf("inserted row r3 builds = %d, want %d", rowBuilds["r3"], pass1Builds["r3"]+1)
							}
						}
					case interPassReplaceSameKey:
						if !h.w.verifyNotify {
							for _, k := range []string{"r0", "r2"} {
								if rowBuilds[k] != pass1Builds[k] || slot.committedByKey[k] != pass1Entries[k] {
									t.Fatalf("stable row %s rebuilt/replaced: builds %d->%d ptrSame=%v",
										k, pass1Builds[k], rowBuilds[k], slot.committedByKey[k] == pass1Entries[k])
								}
							}
							if rowBuilds["r1"] != pass1Builds["r1"]+1 || slot.committedByKey["r1"] == pass1Entries["r1"] {
								t.Fatalf("replaced row r1 not built with fresh entry: builds %d->%d samePtr=%v",
									pass1Builds["r1"], rowBuilds["r1"], slot.committedByKey["r1"] == pass1Entries["r1"])
							}
						}
					case interPassResetAgain:
						if !h.w.verifyNotify {
							for _, k := range []string{"r0", "r1", "r2"} {
								if rowBuilds[k] != pass1Builds[k]+1 {
									t.Fatalf("row %s not rebuilt on inter-pass ResetAgain: %d -> %d", k, pass1Builds[k], rowBuilds[k])
								}
							}
						}
					case interPassNotifyChanged:
						if !h.w.verifyNotify {
							for _, k := range []string{"r0", "r2"} {
								if rowBuilds[k] != pass1Builds[k] {
									t.Fatalf("clean row %s rebuilt on NotifyChanged(r1): %d -> %d", k, pass1Builds[k], rowBuilds[k])
								}
							}
							if rowBuilds["r1"] != pass1Builds["r1"]+1 {
								t.Fatalf("dirty row r1 builds = %d, want %d", rowBuilds["r1"], pass1Builds["r1"]+1)
							}
						}
					}
				})

				switch tc.op {
				case interPassNone:
					if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "p1-r0" {
						t.Fatalf("final r0 = %q, want p1-r0", got)
					}
				case interPassInsert:
					if got := truthFindNode(h, "root/list-col/fe/r3/lbl").text; got != "p2-r3" {
						t.Fatalf("final r3 = %q, want p2-r3", got)
					}
				case interPassReplaceSameKey:
					if got := truthFindNode(h, "root/list-col/fe/r1/lbl").text; got != "p2-r1-new" {
						t.Fatalf("final r1 = %q, want p2-r1-new", got)
					}
				case interPassResetAgain:
					if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "p2-r0-reset" {
						t.Fatalf("final r0 = %q, want p2-r0-reset", got)
					}
				case interPassNotifyChanged:
					if got := truthFindNode(h, "root/list-col/fe/r1/lbl").text; got != "p2-r1-dirty" {
						t.Fatalf("final r1 = %q, want p2-r1-dirty", got)
					}
				}
			})
		})
	}
}

func TestForEachPathStepRollbackPreservesWithThemeLocalGen(t *testing.T) {
	m := NewModel(func(it forEachTruthRowItem) string { return it.key }, forEachTruthRowItem{key: "r0", text: "zero"})
	var rowVal Value[int]
	var failVal Value[bool]
	rowVal.Set(1)
	failVal.Set(false)
	outerRenders := 0
	themeCapture := 1

	faultView := newView(func(cx *Cx) Element {
		if failVal.Get(cx) {
			return Canvas(func(*Painter) { panic("boom path step after WithTheme") }).Size(10)
		}
		return Div().ID("fault-ok").Size(10)
	})
	root := newView(func(cx *Cx) Element {
		outerRenders++
		_ = cx.Theme()
		return Div().ID("root").Column().Child(
			WithTheme(DarkTheme(), func(cx *Cx) Element {
				capV := themeCapture
				return Div().ID("theme-wrap").Child(
					ForEach(m, func(cx *Cx, it forEachTruthRowItem) Element {
						return Text(fmt.Sprintf("%s:%d:%d", it.key, capV, rowVal.Get(cx))).ID("lbl")
					}).ID("fe"),
				)
			}),
			Embed(faultView),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var gen0 uint64
	var slot *forEachSlot
	h.do(func() {
		for _, s := range h.w.forEaches {
			slot = s
		}
		if slot == nil || slot.committedLocalGen == 0 {
			t.Fatalf("expected non-zero committedLocalGen inside WithTheme, got slot=%+v", slot)
		}
		gen0 = slot.committedLocalGen
	})
	renders0 := outerRenders

	// Insert into m and fail via sibling faultView so root stays un-rendered and ForEach takes forEachPathStep.
	h.do(func() {
		m.Insert(1, forEachTruthRowItem{key: "r1", text: "one"})
		rowVal.Set(2)
		failVal.Set(true)
	})
	h.Settle()
	if len(h.Errors()) == 0 {
		t.Fatal("expected faultView failure on forEachPathStep frame")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	if !h.w.verifyNotify && outerRenders != renders0 {
		t.Fatalf("root View unexpectedly re-rendered during forEachPathStep (%d -> %d)", renders0, outerRenders)
	}
	var genErr string
	h.do(func() {
		if slot.committedLocalGen != gen0 {
			genErr = fmt.Sprintf("forEachPathStep rollback clobbered committedLocalGen: %d -> %d", gen0, slot.committedLocalGen)
		}
	})
	if genErr != "" {
		t.Fatal(genErr)
	}

	// Recover and confirm row reactivity remains intact.
	h.do(func() { failVal.Set(false) })
	h.Settle()
	noErrors(t, h)
	if got := truthFindNode(h, "root/theme-wrap/fe/r1/lbl").text; got != "r1:1:2" {
		t.Fatalf("recovered ForEach row = %q, want r1:1:2", got)
	}

	// Re-running WithTheme with updated closure still detects closure change (committedLocalGen != newGen).
	update(h, root, func() { themeCapture = 2 })
	noErrors(t, h)
	if got := truthFindNode(h, "root/theme-wrap/fe/r0/lbl").text; got != "r0:2:2" {
		t.Fatalf("post-rollback WithTheme closure update lost: got %q, want r0:2:2", got)
	}
}

func TestForEachRowUpdateNilToVisibleFollowedBySiblingUpdateNoBoundsPanic(t *testing.T) {
	eachVerifyMode(t, func(t *testing.T, verify bool) {
		type optRow struct {
			key  string
			text string
			hide bool
		}
		m := NewModel(func(it optRow) string { return it.key },
			optRow{key: "a", text: "A-0", hide: false},
			optRow{key: "b", text: "B-0", hide: false},
		)
		rootRenders := 0
		root := newView(func(cx *Cx) Element {
			rootRenders++
			return Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, it optRow) Element {
					if it.hide {
						return nil
					}
					return Text(it.text).ID("lbl")
				}).ID("fe"),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
		defer h.Close()
		noErrors(t, h)
		renders0 := rootRenders

		childTexts := func() []string {
			var texts []string
			h.do(func() {
				div := h.w.presented.byID.get("root")
				for _, ch := range div.children {
					texts = append(texts, ch.text)
				}
			})
			return texts
		}
		if got := childTexts(); !slices.Equal(got, []string{"A-0", "B-0"}) {
			t.Fatalf("initial children = %v, want [A-0 B-0]", got)
		}

		// Same-key hide of row "a" leaves cp.children = [B-0].
		h.do(func() {
			m.Set(0, optRow{key: "a", text: "A-hidden", hide: true})
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("hide a triggered root render (%d -> %d)", renders0, rootRenders)
		}
		if got := childTexts(); !slices.Equal(got, []string{"B-0"}) {
			t.Fatalf("after hiding a, children = %v, want [B-0]", got)
		}

		// Restore row "a" to visible BEFORE updating row "b" in the same callback (2 dirty rows <= 4):
		// forEachRowUpdates must not count staged A against cp.children len(1) when indexing B.
		h.do(func() {
			m.Set(0, optRow{key: "a", text: "A-back", hide: false})
			m.Set(1, optRow{key: "b", text: "B-2", hide: false})
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("restore a + update b triggered root render (%d -> %d)", renders0, rootRenders)
		}
		if got := childTexts(); !slices.Equal(got, []string{"A-back", "B-2"}) {
			t.Fatalf("after restore a + update b, children = %v, want [A-back B-2]", got)
		}

		// Cover visible->nil followed by sibling update in the same callback as well.
		h.do(func() {
			m.Set(0, optRow{key: "a", text: "A-hide2", hide: true})
			m.Set(1, optRow{key: "b", text: "B-3", hide: false})
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && rootRenders != renders0 {
			t.Fatalf("hide a + update b triggered root render (%d -> %d)", renders0, rootRenders)
		}
		if got := childTexts(); !slices.Equal(got, []string{"B-3"}) {
			t.Fatalf("after hide a + update b, children = %v, want [B-3]", got)
		}
	})
}

func TestForEachFullEvaluationNilRowOrderMismatchRejectedWhenOuterChanged(t *testing.T) {
	type item struct {
		key  string
		rank int
	}
	src := NewModel(func(it item) string { return it.key },
		item{key: "a", rank: 1},
		item{key: "b", rank: 2},
	)
	desc := false
	sorted := SortModel(src, func(_ ReadContext, a, b item) int {
		if desc {
			return cmp.Compare(b.rank, a.rank)
		}
		return cmp.Compare(a.rank, b.rank)
	})
	var hostTick Value[int]

	root := newView(func(cx *Cx) Element {
		_ = hostTick.Get(cx)
		return Div().ID("root").Column().Child(
			ForEach(sorted, func(_ *Cx, _ item) Element {
				return nil
			}).ID("fe"),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Flip the comparator without notifying the derived model while also invalidating
	// the enclosing view (outerChanged=true). All rows return nil, so DOM children are
	// unchanged; full evaluation sees the changed order and must reject the frame.
	h.do(func() {
		desc = true
		hostTick.Set(1)
	})
	h.Settle()
	errs := h.Errors()
	if len(errs) == 0 {
		t.Fatal("expected incremental verification error when derived fullEvaluationKeys changed during outerChanged")
	}
	matched := false
	for _, err := range errs {
		if strings.Contains(err.Error(), "during full evaluation") || strings.Contains(err.Error(), "key at index") {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("unexpected verification errors: %v", errs)
	}
}

func TestForEachLocalOutputAndOrderedKeysMatrix(t *testing.T) {
	type sortItem struct {
		key  string
		rank int
	}

	t.Run("ExistingSlotReversedNilRowsRejected", func(t *testing.T) {
		src := NewModel(func(it sortItem) string { return it.key },
			sortItem{key: "a", rank: 1},
			sortItem{key: "b", rank: 2},
		)
		desc := false
		sorted := SortModel(src, func(_ ReadContext, a, b sortItem) int {
			if desc {
				return cmp.Compare(b.rank, a.rank)
			}
			return cmp.Compare(a.rank, b.rank)
		})
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sorted, func(_ *Cx, _ sortItem) Element {
					return nil
				}).ID("fe"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			desc = true
			h.w.markDirty()
		})
		h.Settle()
		errs := h.Errors()
		if len(errs) == 0 {
			t.Fatal("expected incremental verification error on existing ForEach slot key order mismatch")
		}
		matched := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "key at index") || strings.Contains(err.Error(), "during full evaluation") || strings.Contains(err.Error(), "without incremental update") {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("unexpected verification errors: %v", errs)
		}
	})

	t.Run("NewSlotReversedNilRowsRejected", func(t *testing.T) {
		src := NewModel(func(it sortItem) string { return it.key },
			sortItem{key: "a", rank: 1},
			sortItem{key: "b", rank: 2},
		)
		desc := false
		sorted := SortModel(src, func(_ ReadContext, a, b sortItem) int {
			if desc {
				return cmp.Compare(b.rank, a.rank)
			}
			return cmp.Compare(a.rank, b.rank)
		})
		var hostTick Value[int]

		root := newView(func(cx *Cx) Element {
			tick := hostTick.Get(cx)
			return Div().ID("root").Column().Child(
				ForEach(sorted, func(_ *Cx, _ sortItem) Element {
					return nil
				}).ID(fmt.Sprintf("fe%d", tick)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			desc = true
			hostTick.Set(1)
		})
		h.Settle()
		errs := h.Errors()
		if len(errs) == 0 {
			t.Fatal("expected incremental verification error when derived keys changed on new ForEach slot")
		}
		matched := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "during full evaluation") || strings.Contains(err.Error(), "key at index") {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("unexpected verification errors: %v", errs)
		}
	})

	t.Run("AnchoredUncachedReversedNilRowsRejected", func(t *testing.T) {
		src := NewModel(func(it sortItem) string { return it.key },
			sortItem{key: "a", rank: 1},
			sortItem{key: "b", rank: 2},
		)
		desc := false
		sorted := SortModel(src, func(_ ReadContext, a, b sortItem) int {
			if desc {
				return cmp.Compare(b.rank, a.rank)
			}
			return cmp.Compare(a.rank, b.rank)
		})
		var tick Value[int]

		root := newView(func(cx *Cx) Element {
			_ = tick.Get(cx)
			return Div().ID("root").Column().Child(
				Div().ID("anchor").Width(40).Height(20).Child(
					Anchored(Div().ID("panel").Column().Child(
						ForEach(sorted, func(_ *Cx, _ sortItem) Element {
							return nil
						}).ID("fe"),
					)).Position(10, 10),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			desc = true
			tick.Set(1)
		})
		h.Settle()
		errs := h.Errors()
		if len(errs) == 0 {
			t.Fatal("expected incremental verification error when derived keys changed on uncached ForEach")
		}
		matched := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "key at index") || strings.Contains(err.Error(), "during full evaluation") {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("unexpected verification errors: %v", errs)
		}
	})

	t.Run("NewSlotNormalOrderPasses", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		var slotID Value[int]
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(_ *Cx, s string) Element {
					return Text(s).ID("lbl")
				}).ID(fmt.Sprintf("fe%d", slotID.Get(cx))),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() { slotID.Set(1) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/fe1/a/lbl"); n == nil || n.text != "a" {
			t.Fatalf("new slot row a = %+v, want a", n)
		}
		if n := truthFindNode(h, "root/fe1/b/lbl"); n == nil || n.text != "b" {
			t.Fatalf("new slot row b = %+v, want b", n)
		}
	})

	t.Run("NewSlotNestedMemoAndForEachConsistent", func(t *testing.T) {
		outerModel := NewModel(func(s string) string { return s }, "r0", "r1")
		subModel := NewModel(func(s string) string { return s }, "x", "y")
		var slotID Value[int]
		var memoVer Value[int]
		memoVer.Set(1)

		root := newView(func(cx *Cx) Element {
			sid := slotID.Get(cx)
			return Div().ID("root").Column().Child(
				ForEach(outerModel, func(cx *Cx, ok string) Element {
					mv := memoVer.Get(cx)
					return Div().ID("row").Column().Child(
						Memo(mv, func(*Cx) Element {
							return Text(fmt.Sprintf("%s:m%d", ok, mv)).ID("mlbl")
						}),
						ForEach(subModel, func(_ *Cx, sk string) Element {
							return Text(ok + ":" + sk).ID("slbl")
						}).ID("sub"),
					)
				}).ID(fmt.Sprintf("fe%d", sid)),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() { slotID.Set(1) })
		h.Settle()
		noErrors(t, h)

		h.do(func() {
			memoVer.Set(2)
			subModel.Insert(1, "mid")
		})
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/fe1/r0/row/mlbl"); n == nil || n.text != "r0:m2" {
			t.Fatalf("nested memo in new slot = %+v, want r0:m2", n)
		}
		if n := truthFindNode(h, "root/fe1/r1/row/sub/mid/slbl"); n == nil || n.text != "r1:mid" {
			t.Fatalf("nested ForEach in new slot = %+v, want r1:mid", n)
		}
	})

	t.Run("WithThemeReevalUpdatesClosureWhenModelUnchanged", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		var tick Value[int]
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					tVal := tick.Get(cx)
					return Div().ID("fe-wrap").Column().Child(
						ForEach(m, func(_ *Cx, k string) Element {
							return Text(fmt.Sprintf("v%d:%s", tVal, k)).ID("lbl")
						}).ID("fe"),
					)
				}),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() { tick.Set(2) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/fe-wrap/fe/a/lbl"); n == nil || n.text != "v2:a" {
			t.Fatalf("row a = %+v, want v2:a", n)
		}
		if n := truthFindNode(h, "root/fe-wrap/fe/b/lbl"); n == nil || n.text != "v2:b" {
			t.Fatalf("row b = %+v, want v2:b", n)
		}
	})

	t.Run("InheritedWithThemeHistoricalTapeSkipsRows", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		rowBuilds := map[string]int{}
		var sibVal Value[int]
		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("s:%d", sibVal.Get(cx))).ID("sib")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					return Div().ID("fe-wrap").Column().Child(
						ForEach(m, func(cx *Cx, k string) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								rowBuilds[k]++
							}
							return Text(k).ID("lbl")
						}).ID("fe"),
					)
				}),
				Embed(sibView),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		a0, b0 := rowBuilds["a"], rowBuilds["b"]

		h.do(func() { sibVal.Set(42) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && (rowBuilds["a"] != a0 || rowBuilds["b"] != b0) {
			t.Fatalf("inherited WithTheme re-ran ForEach rows: a=%d->%d b=%d->%d", a0, rowBuilds["a"], b0, rowBuilds["b"])
		}
		if n := truthFindNode(h, "root/sib"); n == nil || n.text != "s:42" {
			t.Fatalf("sib = %+v, want s:42", n)
		}
	})

	t.Run("ModelInsertPreservesUnchangedRows", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		builds := map[string]int{}
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					return Div().ID("fe-wrap").Column().Child(
						ForEach(m, func(cx *Cx, k string) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								builds[k]++
							}
							return Text(k).ID("lbl")
						}).ID("fe"),
					)
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		a0, b0 := builds["a"], builds["b"]

		h.do(func() { m.Insert(1, "mid") })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && (builds["a"] != a0 || builds["b"] != b0 || builds["mid"] == 0) {
			t.Fatalf("insert rebuilt existing rows: a=%d->%d b=%d->%d mid=%d", a0, builds["a"], b0, builds["b"], builds["mid"])
		}
		if r := truthFindNode(h, "root/fe-wrap"); r == nil || len(r.children) != 3 ||
			r.children[0].id != "root/fe-wrap/fe/a/lbl" || r.children[1].id != "root/fe-wrap/fe/mid/lbl" || r.children[2].id != "root/fe-wrap/fe/b/lbl" {
			t.Fatalf("unexpected row order after insert: %+v", r)
		}
	})

	t.Run("SingleRowVersionUpdatesOnlyTargetRow", func(t *testing.T) {
		type rowItem struct {
			key  string
			text string
		}
		m := NewModel(func(it rowItem) string { return it.key },
			rowItem{"a", "a0"},
			rowItem{"b", "b0"},
			rowItem{"c", "c0"},
		)
		builds := map[string]int{}
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, it rowItem) Element {
					if !cx.w.verifying() && !cx.w.rechecking {
						builds[it.key]++
					}
					return Text(it.text).ID("lbl")
				}).ID("fe"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		a0, b0, c0 := builds["a"], builds["b"], builds["c"]

		h.do(func() { m.Set(1, rowItem{"b", "b1"}) })
		h.Settle()
		noErrors(t, h)
		if builds["b"] != b0+1 || (!h.w.verifyNotify && (builds["a"] != a0 || builds["c"] != c0)) {
			t.Fatalf("single row update build counts mismatch: a=%d->%d b=%d->%d c=%d->%d", a0, builds["a"], b0, builds["b"], c0, builds["c"])
		}
		if n := truthFindNode(h, "root/fe/b/lbl"); n == nil || n.text != "b1" {
			t.Fatalf("updated row b = %+v, want b1", n)
		}
	})

	t.Run("CorruptedCommittedLocalGenAnomalyDetected", func(t *testing.T) {
		m := NewModel(func(it string) string { return it }, "r0", "r1")
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(_ *Cx, k string) Element {
					return Text(k).ID("lbl")
				}).ID("fe"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 140, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		errCursor := len(h.Errors())
		h.do(func() {
			for _, s := range h.w.forEaches {
				s.committedLocalGen = 99
			}
			h.w.dropViewBuild(h.w.views[root])
			h.w.markDirty()
		})
		h.Settle()
		errs := h.Errors()[errCursor:]
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "ran full row rebuild while enclosing closure output was unchanged") {
			t.Fatalf("expected forEachFull anomaly error, got %v", errs)
		}
	})

	t.Run("StatelessSliceModelDirectVsInherited", func(t *testing.T) {
		type sliceRow struct {
			key string
			val string
		}
		rows := []sliceRow{{"k0", "x0"}, {"k1", "x1"}}
		var wtTick, sibVal Value[int]
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))

		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("sib:%d", sibVal.Get(cx))).ID("sib")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					_ = wtTick.Get(cx)
					return Div().ID("fe-wrap").Column().Child(
						ForEach(Slice(rows, func(r sliceRow) string { return r.key }), func(_ *Cx, r sliceRow) Element {
							return Text(r.val).ID("lbl")
						}).ID("fe"),
					)
				}),
				Embed(sibView),
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 20, 20, paintColor.Get(p))
				}).ID("cv").Size(20),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. Direct evaluation (WithTheme runs, evaluated == true): slice updates propagate.
		h.do(func() {
			rows = []sliceRow{{"k0", "y0"}, {"k1", "y1"}}
			wtTick.Set(1)
		})
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/fe-wrap/fe/k0/lbl"); n == nil || n.text != "y0" {
			t.Fatalf("slice direct eval k0 = %+v, want y0", n)
		}

		// 2. Historical inheritance (sibling update & repaint, evaluated == false): no spurious rebuild or verify error.
		h.do(func() { sibVal.Set(2) })
		h.Settle()
		noErrors(t, h)
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		noErrors(t, h)
		if n := truthFindNode(h, "root/sib"); n == nil || n.text != "sib:2" {
			t.Fatalf("sib = %+v, want sib:2", n)
		}
	})

	t.Run("MultiPassAfterSpliceVerifyUsesActiveStagedBaseline", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		var hostTick Value[int]
		switched := false
		root := newView(func(cx *Cx) Element {
			ht := hostTick.Get(cx)
			return Div().ID("root").Column().Child(
				Div().ID("fe-wrap").Width(float32(100 + m.Len()*20)).Column().OnSizeChange(func(_ *Cx, sz Size) {
					if sz.Width >= 160 && !switched {
						switched = true
						hostTick.Set(1)
					}
				}).Child(
					ForEach(m, func(_ *Cx, k string) Element {
						return Text(fmt.Sprintf("%s:%d", k, ht)).ID("lbl")
					}).ID("fe"),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() { m.Insert(1, "x") })
		h.Settle()
		noErrors(t, h)
		if !switched {
			t.Fatal("expected second layout pass after ForEach splice")
		}
		if r := truthFindNode(h, "root/fe-wrap"); r == nil || len(r.children) != 3 ||
			r.children[0].id != "root/fe-wrap/fe/a/lbl" || r.children[1].id != "root/fe-wrap/fe/x/lbl" || r.children[2].id != "root/fe-wrap/fe/b/lbl" {
			t.Fatalf("unexpected rows after splice + multi-pass: %+v", r)
		}
		if n := truthFindNode(h, "root/fe-wrap/fe/x/lbl"); n == nil || n.text != "x:1" {
			t.Fatalf("inserted row after multi-pass = %+v, want x:1", n)
		}
	})
}

func TestForEachLogicalSlotAndInheritanceMatrix(t *testing.T) {
	t.Run("DivWithForEachSiblingEmbedAnonRootMemoAndForEach", func(t *testing.T) {
		sibModel := NewModel(func(s string) string { return s }, "s0")
		innerModel := NewModel(func(s string) string { return s }, "i0", "i1")
		var memoVal Value[int]
		memoVal.Set(1)
		var viewTick Value[int]
		outerAnonRenders := 0

		anonRootView := newView(func(cx *Cx) Element {
			vt := viewTick.Get(cx)
			if !cx.w.verifying() && !cx.w.rechecking {
				outerAnonRenders++
			}
			mv := memoVal.Get(cx)
			key := struct{ vt, mv int }{vt, mv}
			return Div().Column().Child(
				Memo(key, func(*Cx) Element {
					return Text(fmt.Sprintf("v%d:m%d", vt, mv)).ID("am-lbl")
				}),
				ForEach(innerModel, func(_ *Cx, k string) Element {
					return Text(fmt.Sprintf("%d:%s", vt, k)).ID("ife-lbl")
				}).ID("ife"),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(sibModel, func(_ *Cx, k string) Element {
					return Text(k).ID("s-lbl")
				}).ID("fe"),
				Embed(anonRootView),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var wantKey layoutKey
		var anonDivBefore *node
		h.do(func() {
			rootNode := h.w.presented.byID.get("root")
			if rootNode != nil && len(rootNode.children) >= 2 {
				anonDivBefore = rootNode.children[1]
				if anonDivBefore.slot != nil {
					wantKey = anonDivBefore.slot.key
				}
			}
		})
		if !strings.Contains(wantKey.path, "#c1:") {
			t.Fatalf("expected anonymous Embed root key with #c1:, got %+v", wantKey)
		}

		// 1. Update inner Memo / ForEach via path rebuild (outer anonRootView stays un-rendered).
		r0 := outerAnonRenders
		h.do(func() { innerModel.Insert(1, "imid") })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && outerAnonRenders != r0 {
			t.Fatalf("path rebuild unexpectedly re-rendered anonRootView: %d -> %d", r0, outerAnonRenders)
		}

		var gotKeyAfterPath layoutKey
		h.do(func() {
			rootNode := h.w.presented.byID.get("root")
			if rootNode != nil && len(rootNode.children) >= 2 && rootNode.children[1].slot != nil {
				gotKeyAfterPath = rootNode.children[1].slot.key
			}
		})
		if gotKeyAfterPath != wantKey {
			t.Fatalf("anon Embed key drifted during path rebuild: %+v -> %+v", wantKey, gotKeyAfterPath)
		}

		// 2. Full rebuild of anonRootView via rebuildPathComponentStep/Render also preserves #c1:.
		h.do(func() { viewTick.Set(2) })
		h.Settle()
		noErrors(t, h)
		var gotKeyAfterRender layoutKey
		h.do(func() {
			rootNode := h.w.presented.byID.get("root")
			if rootNode != nil && len(rootNode.children) >= 2 && rootNode.children[1].slot != nil {
				gotKeyAfterRender = rootNode.children[1].slot.key
			}
		})
		if gotKeyAfterRender != wantKey {
			t.Fatalf("anon Embed key drifted during Render rebuild: %+v -> %+v", wantKey, gotKeyAfterRender)
		}
		if n := truthFindNode(h, "root/am-lbl"); n == nil || n.text != "v2:m1" {
			t.Fatalf("am-lbl = %+v, want v2:m1", n)
		}
	})

	t.Run("ForEachDirectEmbedNestedEmbedAndDivEmbedHitRowReusePath", func(t *testing.T) {
		mDirect := NewModel(func(s string) string { return s }, "k0")
		mNested := NewModel(func(s string) string { return s }, "k0")
		mDiv := NewModel(func(s string) string { return s }, "k0")
		var vDirectVal, vNestedVal, vDivVal Value[int]
		vDirectVal.Set(1)
		vNestedVal.Set(10)
		vDivVal.Set(100)

		directRowBuilds, directK1Builds, nestedRowBuilds, divRowBuilds := 0, 0, 0, 0
		vDirect := newView(func(cx *Cx) Element {
			return Div().Column().Child(Text(fmt.Sprintf("d:%d", vDirectVal.Get(cx))).ID("d-lbl"))
		})
		vNestedInner := newView(func(cx *Cx) Element {
			return Div().Column().Child(Text(fmt.Sprintf("n:%d", vNestedVal.Get(cx))).ID("n-lbl"))
		})
		vNestedOuter := newView(func(*Cx) Element { return Embed(vNestedInner) })
		vDivInner := newView(func(cx *Cx) Element {
			return Div().Column().Child(Text(fmt.Sprintf("w:%d", vDivVal.Get(cx))).ID("w-lbl"))
		})

		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("wrap-direct").Column().Child(
					ForEach(mDirect, func(cx *Cx, k string) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							switch k {
							case "k0":
								directRowBuilds++
							case "k1":
								directK1Builds++
							}
						}
						return Embed(vDirect)
					}).ID("fe"),
				),
				Div().ID("wrap-nested").Column().Child(
					ForEach(mNested, func(cx *Cx, _ string) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							nestedRowBuilds++
						}
						return Embed(vNestedOuter)
					}).ID("fe"),
				),
				Div().ID("wrap-div").Column().Child(
					ForEach(mDiv, func(cx *Cx, _ string) Element {
						if !cx.w.verifying() && !cx.w.rechecking {
							divRowBuilds++
						}
						return Div().Column().Child(Text("hdr"), Embed(vDivInner))
					}).ID("fe"),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 280, Height: 240, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Capture caches, outputs, and slot keys before row updates.
		type snap struct {
			rc      *viewBuildCache
			compOut uint64
			slotKey layoutKey
		}
		capSnap := func(wrapID, scope string, childIdx int) snap {
			var out snap
			h.do(func() {
				e := h.w.views[root]
				for k, s := range h.w.forEaches {
					if k.owner == e && k.scope == scope && len(s.committedRows) > 0 {
						entry := s.committedRows[0]
						out.rc = entry.committedCache
						out.compOut = e.comps[entry.comp].output
					}
				}
				wn := h.w.presented.byID.get(wrapID)
				if wn != nil && len(wn.children) > 0 {
					nd := wn.children[0]
					if childIdx >= 0 && childIdx < len(nd.children) {
						nd = nd.children[childIdx]
					}
					if nd.slot != nil {
						out.slotKey = nd.slot.key
					}
				}
			})
			return out
		}
		sDir0 := capSnap("root/wrap-direct", "root/wrap-direct/fe", -1)
		sNes0 := capSnap("root/wrap-nested", "root/wrap-nested/fe", -1)
		sDiv0 := capSnap("root/wrap-div", "root/wrap-div/fe", 1)
		if !strings.Contains(sDir0.slotKey.path, "$fe") || !strings.Contains(sNes0.slotKey.path, "$fe") {
			t.Fatalf("expected row prefix keys on direct/nested Embed, got direct=%+v nested=%+v", sDir0.slotKey, sNes0.slotKey)
		}
		if strings.HasSuffix(sDiv0.slotKey.path, sDir0.slotKey.path) || !strings.Contains(sDiv0.slotKey.path, "#1:") {
			t.Fatalf("expected normal #1: key inside ordinary Div row, got %+v", sDiv0.slotKey)
		}

		// 1. Update inner Embeds via forEachRowUpdates -> must hit row reusePath directly without rebuilding rows.
		db0, nb0, wb0 := directRowBuilds, nestedRowBuilds, divRowBuilds
		h.do(func() {
			vDirectVal.Set(2)
			vNestedVal.Set(20)
			vDivVal.Set(200)
		})
		h.Settle()
		noErrors(t, h)

		if !h.w.verifyNotify && (directRowBuilds != db0 || nestedRowBuilds != nb0 || divRowBuilds != wb0) {
			t.Fatalf("row closure rebuilt instead of hitting reusePath: dir=%d->%d nes=%d->%d div=%d->%d",
				db0, directRowBuilds, nb0, nestedRowBuilds, wb0, divRowBuilds)
		}
		sDir1 := capSnap("root/wrap-direct", "root/wrap-direct/fe", -1)
		sNes1 := capSnap("root/wrap-nested", "root/wrap-nested/fe", -1)
		sDiv1 := capSnap("root/wrap-div", "root/wrap-div/fe", 1)
		if sDir1.rc != sDir0.rc || sDir1.compOut != sDir0.compOut || sDir1.slotKey != sDir0.slotKey {
			t.Fatalf("direct Embed missed reusePath or drifted key: %+v -> %+v", sDir0, sDir1)
		}
		if sNes1.rc != sNes0.rc || sNes1.compOut != sNes0.compOut || sNes1.slotKey != sNes0.slotKey {
			t.Fatalf("nested Embed missed reusePath or drifted key: %+v -> %+v", sNes0, sNes1)
		}
		if sDiv1.rc != sDiv0.rc || sDiv1.compOut != sDiv0.compOut || sDiv1.slotKey != sDiv0.slotKey {
			t.Fatalf("div-wrapped Embed missed reusePath or drifted key: %+v -> %+v", sDiv0, sDiv1)
		}

		// 2. Simultaneously splice mDirect (insert "k1" at tail) AND update vDirectVal -> must hit forEachSplicePath reusePath!
		db1 := directRowBuilds
		h.do(func() {
			mDirect.Insert(1, "k1")
			vDirectVal.Set(3)
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && (directRowBuilds != db1 || directK1Builds != 1) {
			t.Fatalf("forEachSplicePath k0=%d->%d (want equal), k1=%d (want 1)", db1, directRowBuilds, directK1Builds)
		}
		sDir2 := capSnap("root/wrap-direct", "root/wrap-direct/fe", -1)
		if sDir2.rc != sDir1.rc || sDir2.compOut != sDir1.compOut || sDir2.slotKey != sDir1.slotKey {
			t.Fatalf("forEachSplicePath did not retain row cache/output/key: %+v -> %+v", sDir1, sDir2)
		}
		if n := truthFindNode(h, "root/wrap-direct/fe/k0/d-lbl"); n == nil || n.text != "d:3" {
			t.Fatalf("updated direct Embed after splice = %+v, want d:3", n)
		}
	})

	t.Run("OuterForEachRowAnonDivInnerForEachSlotStability", func(t *testing.T) {
		type outerItem struct {
			key string
			ver int
		}
		outerM := NewModel(func(it outerItem) string { return it.key }, outerItem{"k0", 1})
		innerEmpty := NewModel(func(s string) string { return s })
		innerActive := NewModel(func(s string) string { return s }, "x0")
		var rowTick Value[int]

		root := newView(func(cx *Cx) Element {
			return Div().ID("r").Column().Child(
				ForEach(outerM, func(cx *Cx, it outerItem) Element {
					rt := rowTick.Get(cx)
					return Div().Column().Child(
						Text(fmt.Sprintf("%s:%d:%d", it.key, it.ver, rt)).ID("o-lbl"),
						ForEach(innerEmpty, func(_ *Cx, s string) Element { return Text(s).ID("e-lbl") }).ID("inner-empty"),
						ForEach(innerActive, func(_ *Cx, s string) Element { return Text(s).ID("a-lbl") }).ID("inner-active"),
					)
				}).ID("outer"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		checkKey := func(idx int, wantPrefix string) layoutKey {
			var k layoutKey
			h.do(func() {
				rn := h.w.presented.byID.get("r")
				if rn != nil && idx < len(rn.children) && rn.children[idx].slot != nil {
					k = rn.children[idx].slot.key
				}
			})
			if !strings.Contains(k.path, wantPrefix) {
				t.Fatalf("row[%d] anon Div key = %+v, want prefix %q", idx, k, wantPrefix)
			}
			return k
		}
		k0 := checkKey(0, "$fe0:k0/:")

		// 1. Single row update.
		h.do(func() { rowTick.Set(2) })
		h.Settle()
		noErrors(t, h)
		if got := checkKey(0, "$fe0:k0/:"); got != k0 {
			t.Fatalf("single row update changed anon container key: %+v -> %+v", k0, got)
		}

		// 2. Insert second row, then reorder rows.
		h.do(func() { outerM.Insert(1, outerItem{"k1", 1}) })
		h.Settle()
		noErrors(t, h)
		checkKey(0, "$fe0:k0/:")
		checkKey(1, "$fe0:k1/:")

		h.do(func() { outerM.Swap(0, 1) })
		h.Settle()
		noErrors(t, h)
		checkKey(0, "$fe0:k1/:")
		checkKey(1, "$fe0:k0/:")
	})

	t.Run("InheritedWithThemeCorruptedLocalGenDiagnosticWithoutDropBuild", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		var sibVal Value[int]
		sibView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("s:%d", sibVal.Get(cx))).ID("sib")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(nil, func(*Cx) Element {
					return Div().ID("fe-wrap").Column().Child(
						ForEach(m, func(_ *Cx, k string) Element {
							return Text(k).ID("lbl")
						}).ID("fe"),
					)
				}),
				Embed(sibView),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 160, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Corrupt committedLocalGen without dropViewBuild so WithTheme/ForEach remain on historical inheritance (!evaluated).
		errCursor := len(h.Errors())
		h.do(func() {
			for _, s := range h.w.forEaches {
				s.committedLocalGen = 99
			}
			sibVal.Set(42)
		})
		h.Settle()
		errs := h.Errors()[errCursor:]
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "inherited mismatched local output generation") {
			t.Fatalf("expected historical local gen mismatch diagnostic, got %v", errs)
		}
	})

	t.Run("MultiPassValidInheritanceNormalInheritanceAndRepaintZeroFalsePositive", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		var themeTick, sibVal Value[int]
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		pass2Triggered := false
		innerRenders := 0
		themeCalls := 0
		feRowCalls := 0
		var pass1Seq uint64
		var pass1Cache *viewBuildCache
		var preCommitChecked bool
		var preCommitErr string

		// innerHost reads themeTick in its Render, driving WithTheme+ForEach in pass 1,
		// while pass 2 inherits innerHost via reuseWhole (evaluated == false, active == staged != committed).
		var innerHost *observedTestView
		innerHost = &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			tv := themeTick.Get(cx)
			if !cx.w.verifying() && !cx.w.rechecking {
				innerRenders++
			}
			return Div().ID("ih").Column().Child(
				WithTheme(nil, func(cx *Cx) Element {
					if !cx.w.verifying() && !cx.w.rechecking {
						themeCalls++
					}
					return Div().ID("fe-wrap").Column().Child(
						ForEach(m, func(_ *Cx, k string) Element {
							if !cx.w.verifying() && !cx.w.rechecking {
								feRowCalls++
							}
							return Text(fmt.Sprintf("%s:%d", k, tv)).ID("lbl")
						}).ID("fe"),
					)
				}),
			)
		})}
		var pass1Renders, pass1ThemeCalls, pass1RowCalls int
		sibView := newView(func(cx *Cx) Element {
			sv := sibVal.Get(cx)
			if pass2Triggered && !preCommitChecked && !cx.w.verifying() && !cx.w.rechecking {
				preCommitChecked = true
				switch {
				case cx.w.views[innerHost].build != pass1Cache || pass1Cache == nil:
					preCommitErr = fmt.Sprintf("pass 2 did not reuse pass 1 innerHost cache: %p vs %p", cx.w.views[innerHost].build, pass1Cache)
				case innerRenders != pass1Renders || themeCalls != pass1ThemeCalls || feRowCalls != pass1RowCalls:
					preCommitErr = fmt.Sprintf("pass 2 unexpectedly rebuilt innerHost/WithTheme/ForEach: r=%d->%d t=%d->%d fe=%d->%d",
						pass1Renders, innerRenders, pass1ThemeCalls, themeCalls, pass1RowCalls, feRowCalls)
				}
				if preCommitErr == "" {
					var slot *forEachSlot
					for k, s := range cx.w.forEaches {
						if k.owner == cx.w.views[innerHost] && s != nil {
							slot = s
							break
						}
					}
					switch {
					case slot == nil || !slot.stagedRebuilt || !slot.committedValid:
						preCommitErr = fmt.Sprintf("pre-commit ForEach slot state invalid: %+v", slot)
					case slot.stagedLocalGen == 0 || slot.stagedLocalGen <= slot.committedLocalGen || slot.activeLocalGen() != slot.stagedLocalGen:
						preCommitErr = fmt.Sprintf("pre-commit localGen mismatch: committed=%d staged=%d active=%d",
							slot.committedLocalGen, slot.stagedLocalGen, slot.activeLocalGen())
					default:
						evalCalls := cx.w.verify.calls[forEachEvalVerifyKey(slot.slotKey)]
						localCalls := cx.w.verify.calls[localOutputVerifyKey("theme", "root/box/ih", "")]
						if len(evalCalls) != 1 || len(localCalls) != 1 {
							preCommitErr = fmt.Sprintf("pre-commit tape counts mismatch: eval=%d local=%d", len(evalCalls), len(localCalls))
						} else {
							es := evalCalls[0].value.(forEachEvalStamp)
							ls := localCalls[0].value.(localOutputStamp)
							if es.uncached || es.pass != pass1Seq || es.pass >= cx.w.passSeq || es.local != slot.stagedLocalGen {
								preCommitErr = fmt.Sprintf("pre-commit ForEachEval stamp mismatch: %+v pass1=%d cur=%d staged=%d",
									es, pass1Seq, cx.w.passSeq, slot.stagedLocalGen)
							} else if ls.pass != pass1Seq || ls.pass >= cx.w.passSeq || ls.local != slot.stagedLocalGen {
								preCommitErr = fmt.Sprintf("pre-commit LocalOutput stamp mismatch: %+v pass1=%d cur=%d staged=%d",
									ls, pass1Seq, cx.w.passSeq, slot.stagedLocalGen)
							}
						}
					}
				}
			}
			return Text(fmt.Sprintf("sib:%d", sv)).ID("sib")
		})
		root := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("box").Width(float32(100+themeTick.Get(cx)*20)).Height(60).OnSizeChange(func(cx *Cx, sz Size) {
					if sz.Width >= 120 && !pass2Triggered {
						pass2Triggered = true
						pass1Seq = cx.w.passSeq
						pass1Cache = cx.w.views[innerHost].build
						pass1Renders = innerRenders
						pass1ThemeCalls = themeCalls
						pass1RowCalls = feRowCalls
						sibVal.Set(5)
					}
				}).Child(
					Embed(innerHost),
				),
				Embed(sibView),
				Canvas(func(p *Painter) {
					p.FillRect(0, 0, 20, 20, paintColor.Get(p))
				}).ID("cv").Size(20),
			)
		})}
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// 1. Multi-pass where pass 1 updates innerHost.Render+WithTheme+ForEach (stagedLocalGen > committedLocalGen)
		// and pass 2 inherits innerHost via reuseWhole with all 5 pre-commit conditions satisfied.
		h.do(func() { themeTick.Set(1) })
		h.Settle()
		noErrors(t, h)
		if !pass2Triggered || !preCommitChecked || preCommitErr != "" {
			t.Fatalf("multi-pass pre-commit inheritance check failed: pass2=%v checked=%v err=%s", pass2Triggered, preCommitChecked, preCommitErr)
		}

		// 2. Normal historical inheritance on subsequent sibling-only frame (innerHost stays reused without callbacks).
		rBeforeHist, tBeforeHist, feBeforeHist := innerRenders, themeCalls, feRowCalls
		var reusedBeforeHist int
		h.do(func() { reusedBeforeHist = h.w.reusedViews; sibVal.Set(6) })
		h.Settle()
		noErrors(t, h)
		if innerRenders != rBeforeHist || themeCalls != tBeforeHist || feRowCalls != feBeforeHist {
			t.Fatalf("historical sibling frame rebuilt inherited innerHost: r=%d->%d t=%d->%d fe=%d->%d",
				rBeforeHist, innerRenders, tBeforeHist, themeCalls, feBeforeHist, feRowCalls)
		}
		h.do(func() {
			if h.w.reusedViews <= reusedBeforeHist {
				t.Fatalf("expected historical reuse on innerHost: reusedViews %d -> %d", reusedBeforeHist, h.w.reusedViews)
			}
		})

		// 3. Pure repaint frame.
		h.do(func() { paintColor.Set(RGB(0x445566)) })
		h.Settle()
		noErrors(t, h)
		var repaintedOK bool
		h.do(func() { repaintedOK = h.w.presented.repainted })
		if !repaintedOK {
			t.Fatal("expected pure repaint to succeed with zero false positives")
		}
	})
}

func TestForEachTransactionAndSiblingRootMatrix(t *testing.T) {
	t.Run("BatchReverseMixedNilTogglesAndHeadInsertIndexCalibration", func(t *testing.T) {
		for _, k := range []int{1, 2, 4, 5, 16} {
			t.Run(fmt.Sprintf("k=%d", k), func(t *testing.T) {
				const total = 24
				// Pre-allocate total+1 slots up front so Value backing addresses remain stable across Insert(0, ...).
				vals := make([]Value[int], total+1)
				items := make([]string, total)
				for i := range total {
					items[i] = fmt.Sprintf("r%02d", i)
					if i%3 == 0 {
						vals[i].Set(1)
					} else {
						vals[i].Set(0)
					}
				}
				m := NewModel(func(s string) string { return s }, items...)
				root := newView(func(*Cx) Element {
					return Div().ID("root").Column().Child(
						ForEach(m, func(cx *Cx, key string) Element {
							var idx int
							fmt.Sscanf(key, "r%d", &idx)
							v := vals[idx].Get(cx)
							if v <= 0 {
								return nil
							}
							return Div().ID("box").Child(Text(fmt.Sprintf("%s:%d", key, v)).ID("lbl"))
						}).ID("fe"),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 400, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				var visBefore int
				h.do(func() { visBefore = len(h.w.presented.byID.get("root").children) })

				// Dirty indices in descending order with mixed nil<->non-nil toggles and strictly non-zero net displacement.
				h.do(func() {
					for step := k - 1; step >= 0; step-- {
						idx := 1 + step
						if idx%3 == 0 {
							vals[idx].Set(0)
						} else {
							vals[idx].Set(10 + idx)
						}
					}
				})
				h.Settle()
				noErrors(t, h)

				// Pre-insert check: verify non-zero visible delta, record exact cache pointers & pre-insert indices.
				preCaches := make(map[string]*viewBuildCache, total)
				preIndices := make(map[string]int, total)
				var preErr string
				h.do(func() {
					div := h.w.presented.byID.get("root")
					if div == nil {
						preErr = "missing root Div"
						return
					}
					if len(div.children) == visBefore {
						preErr = fmt.Sprintf("k=%d expected non-zero visible displacement, stayed at %d", k, visBefore)
						return
					}
					var slot *forEachSlot
					for _, s := range h.w.forEaches {
						slot = s
					}
					vis := 0
					for _, row := range slot.committedRows {
						if curNode := row.currentNode(); curNode != nil {
							if row.committedCache == nil || row.committedCache.input.index != vis {
								preErr = fmt.Sprintf("k=%d pre-insert row %q cache index = %v, want %d", k, row.key, row.committedCache, vis)
								return
							}
							if div.children[vis] != curNode {
								preErr = fmt.Sprintf("k=%d pre-insert physical child[%d] mismatch for %q", k, vis, row.key)
								return
							}
							preCaches[row.key] = row.committedCache
							preIndices[row.key] = vis
							vis++
						}
					}
					if vis != len(div.children) {
						preErr = fmt.Sprintf("k=%d pre-insert visible rows=%d != children=%d", k, vis, len(div.children))
					}
				})
				if preErr != "" {
					t.Fatal(preErr)
				}

				// Head-insert while keeping all existing rows and calibrating indices cleanly without moving Value storage.
				h.do(func() {
					vals[total].Set(99)
					m.Insert(0, fmt.Sprintf("r%02d", total))
				})
				h.Settle()
				noErrors(t, h)

				// Post-insert check: confirm same *viewBuildCache pointers shifted index by +1 and match physical DOM 1:1.
				var postErr string
				h.do(func() {
					div := h.w.presented.byID.get("root")
					if div == nil {
						postErr = "missing root Div"
						return
					}
					var slot *forEachSlot
					for _, s := range h.w.forEaches {
						slot = s
					}
					vis := 0
					for _, row := range slot.committedRows {
						if curNode := row.currentNode(); curNode != nil {
							if row.committedCache == nil || row.committedCache.input.index != vis {
								postErr = fmt.Sprintf("k=%d post-insert row %q cache index = %d, want %d", k, row.key, row.committedCache.input.index, vis)
								return
							}
							if prevCache, ok := preCaches[row.key]; ok {
								if row.committedCache != prevCache {
									postErr = fmt.Sprintf("k=%d row %q replaced cache %p -> %p instead of reusing", k, row.key, prevCache, row.committedCache)
									return
								}
								if want := preIndices[row.key] + 1; row.committedCache.input.index != want {
									postErr = fmt.Sprintf("k=%d row %q shifted index = %d, want %d", k, row.key, row.committedCache.input.index, want)
									return
								}
							}
							if div.children[vis] != curNode {
								postErr = fmt.Sprintf("k=%d post-insert physical child[%d] mismatch for %q", k, vis, row.key)
								return
							}
							vis++
						}
					}
					if vis != len(div.children) {
						postErr = fmt.Sprintf("k=%d post-insert visible rows=%d != children=%d", k, vis, len(div.children))
					}
				})
				if postErr != "" {
					t.Fatal(postErr)
				}
			})
		}
	})

	t.Run("ToolbarDirtyRowFirstIntroducesOverflowOffVerifierCollectsOnce", func(t *testing.T) {
		var useToolbar Value[bool]
		var triggerVal Value[int]
		m := NewModel(func(s string) string { return s }, "r0", "r1")
		var builtToolbarNodes []*node
		var checkErr string
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, key string) Element {
					if key == "r0" && useToolbar.Get(cx) {
						return Toolbar("tb0").Width(80).Child(
							Button("a1", "ExtremelyWideOne"),
							Button("a2", "ExtremelyWideTwo"),
							Button("a3", "ExtremelyWideThree"),
						)
					}
					if key == "r1" {
						return Toolbar("tb1").Width(80).Child(
							Button("b1", "ExtremelyWideB1"),
							Button("b2", "ExtremelyWideB2"),
							Button("b3", "ExtremelyWideB3"),
						)
					}
					return Text("plain").ID("p")
				}).ID("fe"),
				Observe(func(cx *Cx) Element {
					tv := triggerVal.Get(cx)
					if tv > 0 && cx.w.activeBuilder != nil {
						builtToolbarNodes = builtToolbarNodes[:0]
						seen := map[*node]int{}
						for _, tb := range cx.w.activeBuilder.toolbars {
							builtToolbarNodes = append(builtToolbarNodes, tb.tbNode)
							seen[tb.tbNode]++
							if seen[tb.tbNode] > 1 {
								checkErr = fmt.Sprintf("duplicate toolbar collection for %s", tb.tbNode.id)
							}
						}
					}
					return Text(fmt.Sprint(tv)).ID("obs")
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: false})
		defer h.Close()
		noErrors(t, h)

		// Dirty r0 introduces Toolbar for the first time alongside clean r1 Toolbar -> each collected once!
		h.do(func() {
			useToolbar.Set(true)
			triggerVal.Set(1)
		})
		h.Settle()
		noErrors(t, h)
		if checkErr != "" {
			t.Fatal(checkErr)
		}
		if len(builtToolbarNodes) != 2 {
			t.Fatalf("expected 2 unique toolbars collected, got %d", len(builtToolbarNodes))
		}
	})

	t.Run("SiblingForEachShiftSameRootEmbedAndSharedAnonRowRootThemeSplit", func(t *testing.T) {
		// 1. Sibling ForEach A growth shifts sibling ForEach B with same-root Embed(cleanWrapper -> deepView)
		// while deepView updates cleanly via path reuse and calibrates rc.input.index.
		feA := NewModel(func(s string) string { return s }, "a0")
		feB := NewModel(func(s string) string { return s }, "b0")
		var deepVal Value[int]
		deepVal.Set(1)
		outerRenders := 0
		deepView := newView(func(cx *Cx) Element {
			return Text(fmt.Sprintf("deep:%d", deepVal.Get(cx))).ID("deep-lbl")
		})
		outerRowView := newView(func(cx *Cx) Element {
			if !cx.w.verifying() && !cx.w.rechecking {
				outerRenders++
			}
			return Div().ID("wrap").Column().Child(
				Text("clean").ID("clean"),
				Embed(deepView),
			)
		})
		rootEmbed := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(feA, func(_ *Cx, k string) Element { return Text(k).ID("a") }).ID("fa"),
				ForEach(feB, func(_ *Cx, _ string) Element { return Embed(outerRowView) }).ID("fb"),
			)
		})
		hEmbed := NewHeadless(rootEmbed, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: true})
		defer hEmbed.Close()
		noErrors(t, hEmbed)
		var rc0 *viewBuildCache
		var wrapCache0 *viewBuildCache
		var pathBefore int
		var initErr string
		hEmbed.do(func() {
			for k, s := range hEmbed.w.forEaches {
				if strings.HasSuffix(k.scope, "/fb") && len(s.committedRows) == 1 {
					rc0 = s.committedRows[0].committedCache
				}
			}
			if oe := hEmbed.w.views[outerRowView]; oe != nil {
				wrapCache0 = oe.build
			}
			if rc0 == nil || wrapCache0 == nil || rc0.input.index != 1 || wrapCache0.input.index != 1 || wrapCache0.root != rc0.root {
				initErr = fmt.Sprintf("expected feB row cache and outerRowView cache sharing root at index 1, got rc0=%+v wrap=%+v", rc0, wrapCache0)
			}
			pathBefore = hEmbed.w.pathViews
		})
		if initErr != "" {
			t.Fatal(initErr)
		}
		if outerRenders != 1 {
			t.Fatalf("expected 1 initial outerRowView render, got %d", outerRenders)
		}

		// Simultaneously append to feA (shifting feB index 1->2) and dirty deepVal inside clean outerRowView.
		hEmbed.do(func() {
			feA.Append("a1")
			deepVal.Set(2)
		})
		hEmbed.Settle()
		noErrors(t, hEmbed)
		if outerRenders != 1 {
			t.Fatalf("shifted clean wrapper outerRowView re-rendered: %d != 1", outerRenders)
		}
		var shiftErr string
		hEmbed.do(func() {
			var cur *viewBuildCache
			for k, s := range hEmbed.w.forEaches {
				if strings.HasSuffix(k.scope, "/fb") && len(s.committedRows) == 1 {
					cur = s.committedRows[0].committedCache
				}
			}
			var curWrap *viewBuildCache
			if oe := hEmbed.w.views[outerRowView]; oe != nil {
				curWrap = oe.build
			}
			if cur != rc0 || curWrap != wrapCache0 || cur.input.index != 2 || wrapCache0.input.index != 2 || wrapCache0.root != rc0.root {
				shiftErr = fmt.Sprintf("expected same row cache %p and wrap cache %p calibrated to index 2 with same root, got cur=%p wrap=%p idx=%v/%v",
					rc0, wrapCache0, cur, curWrap, cur, wrapCache0)
				return
			}
			if hEmbed.w.pathViews <= pathBefore {
				shiftErr = fmt.Sprintf("expected path reuse increment on clean wrapper + deep dirty: %d -> %d", pathBefore, hEmbed.w.pathViews)
				return
			}
			pathBefore = hEmbed.w.pathViews
		})
		if shiftErr != "" {
			t.Fatal(shiftErr)
		}
		if lbl := truthFindNode(hEmbed, "root/fb/b0/wrap/deep-lbl"); lbl == nil || lbl.text != "deep:2" {
			t.Fatalf("shifted deep-lbl = %+v, want deep:2", lbl)
		}

		// Follow-up deep dirty update without sibling splice reuses the calibrated index=2 path cleanly.
		hEmbed.do(func() { deepVal.Set(3) })
		hEmbed.Settle()
		noErrors(t, hEmbed)
		if outerRenders != 1 {
			t.Fatalf("post-shift deep update re-rendered clean outerRowView: %d != 1", outerRenders)
		}
		var followErr string
		hEmbed.do(func() {
			var followWrap *viewBuildCache
			if oe := hEmbed.w.views[outerRowView]; oe != nil {
				followWrap = oe.build
			}
			if followWrap != wrapCache0 || wrapCache0.input.index != 2 || rc0.input.index != 2 || wrapCache0.root != rc0.root || hEmbed.w.pathViews <= pathBefore {
				followErr = fmt.Sprintf("post-shift path reuse mismatch: wrap=%p/%p idx=%d/%d rootMatch=%v pathViews=%d->%d",
					followWrap, wrapCache0, wrapCache0.input.index, rc0.input.index, wrapCache0.root == rc0.root, pathBefore, hEmbed.w.pathViews)
			}
		})
		if followErr != "" {
			t.Fatal(followErr)
		}
		if lbl := truthFindNode(hEmbed, "root/fb/b0/wrap/deep-lbl"); lbl == nil || lbl.text != "deep:3" {
			t.Fatalf("follow-up deep-lbl = %+v, want deep:3", lbl)
		}

		// 2. Two anonymous sibling ForEach A & B in same Div with identical key "k0":
		// B later introduces "k0" under DarkTheme while A holds "k0" under LightTheme.
		type sibRow struct {
			key string
		}
		mA := NewModel(func(r sibRow) string { return r.key }, sibRow{"k0"})
		mB := NewModel(func(r sibRow) string { return r.key })
		var lightVal, darkVal Value[int]
		lightVal.Set(10)
		darkVal.Set(20)
		var paintColor Value[Color]
		paintColor.Set(RGB(0x112233))
		sharedComp := &localCallbackComp{buildFn: func(cx *Cx) Element {
			if themesEqual(cx.Theme(), DarkTheme()) {
				return Text(fmt.Sprintf("D:%d", darkVal.Get(cx)))
			}
			return Text(fmt.Sprintf("L:%d", lightVal.Get(cx)))
		}}
		rootSib := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				ForEach(mA, func(*Cx, sibRow) Element {
					return WithTheme(LightTheme(), func(*Cx) Element { return sharedComp })
				}),
				ForEach(mB, func(*Cx, sibRow) Element {
					return WithTheme(DarkTheme(), func(*Cx) Element { return sharedComp })
				}),
				Canvas(func(pt *Painter) {
					pt.FillRect(0, 0, 20, 20, paintColor.Get(pt))
				}).ID("cv").Size(20),
			)
		})
		hSib := NewHeadless(rootSib, HeadlessOptions{Width: 280, Height: 180, verifyIncremental: true})
		defer hSib.Close()
		noErrors(t, hSib)

		// Second anonymous ForEach B introduces key "k0" with DarkTheme on sharedComp.
		hSib.do(func() { mB.Append(sibRow{"k0"}) })
		hSib.Settle()
		noErrors(t, hSib)

		// Verify both subscriptions are independent and update independently.
		hSib.do(func() { darkVal.Set(22) })
		hSib.Settle()
		noErrors(t, hSib)
		hSib.do(func() { lightVal.Set(15) })
		hSib.Settle()
		noErrors(t, hSib)

		hSib.do(func() {
			div := hSib.w.presented.byID.get("root")
			if div == nil || len(div.children) < 2 {
				t.Fatalf("unexpected children under root: %+v", div)
			}
			if div.children[0].text != "L:15" || div.children[1].text != "D:22" {
				t.Fatalf("anonymous sibling ForEach shared comp outputs = (%q, %q), want (L:15, D:22)", div.children[0].text, div.children[1].text)
			}
			paintColor.Set(RGB(0x445566))
		})
		hSib.Settle()
		noErrors(t, hSib)
		hSib.do(func() {
			if !hSib.w.presented.repainted {
				t.Fatal("expected legal repaint after anonymous sibling ForEach shared component split")
			}
		})
	})
}
