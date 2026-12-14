package ui

import (
	"fmt"
	"strings"
	"testing"
)

type fe3aRowItem struct {
	key  string
	text string
}

type fe3aKeyedState struct {
	token int
}

type fe3aTrackedComp struct {
	ComponentBase
	id     string
	val    *Value[string]
	builds *int
	seq    int
}

func (c *fe3aTrackedComp) Build(cx *Cx) Element {
	*c.builds++
	ks := KeyedState[fe3aKeyedState](cx, "ks-"+c.id)
	if ks.token == 0 {
		c.seq++
		ks.token = c.seq
	}
	v := ""
	if c.val != nil {
		v = c.val.Get(cx)
	}
	return Text(fmt.Sprintf("%s:%s:%d", c.id, v, ks.token)).ID("fe3a-comp-" + c.id)
}

type fe3aFaultComp struct {
	ComponentBase
	fail *bool
}

func (c *fe3aFaultComp) Build(cx *Cx) Element {
	if *c.fail {
		panic("boom verify fe3a")
	}
	return Div().ID("fault-ok").Size(10)
}

func TestForEach3AConsecutiveFailuresRepaintAndFullRecovery(t *testing.T) {
	t.Run("ProductionRealModelSpliceTwoFailuresRepaintRecover", func(t *testing.T) {
		t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
		var v0, vNew Value[string]
		v0.Set("v0")
		vNew.Set("new")

		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
			fe3aRowItem{key: "r1", text: "one"},
			fe3aRowItem{key: "r2", text: "two"},
		)

		rowBuilds := map[string]int{}
		dynBuilds := 0
		memoBuilds := 0
		includeDyn := true
		fail := false
		memoKey := "stable"

		var compR0Builds, compNewBuilds int
		rowTokSeq := 0
		compR0 := &fe3aTrackedComp{id: "r0", val: &v0, builds: &compR0Builds}

		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom fe3a") }).Size(10)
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
					return Text("memo:" + memoKey).ID("fe3a-memo")
				}),
				ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
					rowBuilds[it.key]++
					ks := KeyedState[fe3aKeyedState](cx, "row-ks")
					if ks.token == 0 {
						rowTokSeq++
						ks.token = rowTokSeq
					}
					if it.key == "r0" {
						return Div().ID("box").Child(compR0, Text(fmt.Sprintf("%s:%d", it.text, ks.token)).ID("lbl"))
					}
					if strings.HasPrefix(it.key, "new") {
						subComp := &fe3aTrackedComp{id: it.key, val: &vNew, builds: &compNewBuilds}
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
			m.Insert(0, fe3aRowItem{key: "new1", text: "n1"})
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
			m.Insert(1, fe3aRowItem{key: "new2", text: "n2"})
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

		// Immediate Hover repaint must succeed using presented [r0, r1, r2] with zero row rebuilds.
		r0BeforeHover := rowBuilds["r0"]
		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		if !h.w.verifyNotify && rowBuilds["r0"] != r0BeforeHover {
			t.Fatalf("hover repaint rebuilt ForEach row r0: %d -> %d", r0BeforeHover, rowBuilds["r0"])
		}

		// Frame 3 recovery: revert pending transient model items and recover cleanly, dropping dynamic comp.
		// Notice root.dirty stayed false -> root e.el reused with unchanged e.output!
		// Note: r0 and r2 kept their original Model rowVersionAt across Reset, whereas r1 was
		// removed in Failure 1 and re-added by Reset (receiving a fresh rowVersionAt).
		r0BeforeRecover := rowBuilds["r0"]
		r2BeforeRecover := rowBuilds["r2"]
		compR0BeforeRecover := compR0Builds
		h.do(func() {
			m.Reset([]fe3aRowItem{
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
		h.do(func() {
			dynLeft = len(h.w.dynamicComponents)
			newLeft = len(h.w.newComponents)
		})
		if dynLeft != 0 || newLeft != 0 {
			t.Fatalf("dynamicComponents leaked after recovery: dyn=%d new=%d", dynLeft, newLeft)
		}

		// Row r0's Value subscription & KeyedState must continue to work cleanly.
		r2BeforeV0 := rowBuilds["r2"]
		h.do(func() { v0.Set("v0-updated") })
		h.Settle()
		noErrors(t, h)
		if got := truthFindNode(h, "fe3a-comp-r0").text; got != "r0:v0-updated:1" {
			t.Fatalf("restored row r0 child Value/KeyedState broken: got %q, want r0:v0-updated:1", got)
		}
		if !h.w.verifyNotify && rowBuilds["r2"] != r2BeforeV0 {
			t.Fatalf("v0.Set on r0 rebuilt sibling r2: %d -> %d", r2BeforeV0, rowBuilds["r2"])
		}
	})

	t.Run("VerifyIncrementalNoPendingVersionDoubleFailRepaintRecover", func(t *testing.T) {
		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
			fe3aRowItem{key: "r1", text: "one"},
		)
		rowBuilds := map[string]int{}
		fail := false
		includeDyn := true
		dynBuilds := 0

		faultComp := &fe3aFaultComp{fail: &fail}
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
				Memo("m", func(*Cx) Element { return Text("memo-v").ID("fe3a-v-memo") }),
				ForEach(m, func(_ *Cx, it fe3aRowItem) Element {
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

		// Without pending Value/Model version change across failure -> repaint -> recovery, verify mode stays clean.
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

		r0BeforeHover := rowBuilds["r0"]
		if err := h.Hover("root/hover"); err != nil {
			t.Fatal(err)
		}
		assertStateRepaint(t, h, true)
		if !h.w.verifyNotify && rowBuilds["r0"] != r0BeforeHover {
			t.Fatalf("verify-mode hover rebuilt row: %d -> %d", r0BeforeHover, rowBuilds["r0"])
		}

		r0BeforeRecover := rowBuilds["r0"]
		r1BeforeRecover := rowBuilds["r1"]
		h.do(func() {
			fail = false
			includeDyn = false
			h.w.invalidate(dynHostView)
			h.w.invalidate(faultView)
		})
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && (rowBuilds["r0"] != r0BeforeRecover || rowBuilds["r1"] != r1BeforeRecover) {
			t.Fatalf("verify-mode recovery rebuilt unchanged rows: r0 %d->%d r1 %d->%d",
				r0BeforeRecover, rowBuilds["r0"], r1BeforeRecover, rowBuilds["r1"])
		}
	})
}

func TestForEach3ARemovedInPass0RevivedInPass1FinalMembershipDiff(t *testing.T) {
	t.Run("Pass0RemovedBAndAddedDThenPass1RevivesB", func(t *testing.T) {
		var vB, vD Value[string]
		vB.Set("B1")
		vD.Set("D1")

		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "A", text: "a"},
			fe3aRowItem{key: "B", text: "b"},
			fe3aRowItem{key: "C", text: "c"},
		)
		var bBuilds, dBuilds int
		compB := &fe3aTrackedComp{id: "B", val: &vB, builds: &bBuilds}
		compD := &fe3aTrackedComp{id: "D", val: &vD, builds: &dBuilds}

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
					m.Insert(1, fe3aRowItem{key: "B", text: "b"})
					cx.Notify()
				}
			})
			return Div().ID("root").Column().Child(
				watch,
				ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
					ks := KeyedState[fe3aKeyedState](cx, "row-ks")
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
			m.Insert(1, fe3aRowItem{key: "D", text: "d"})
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
		if got := truthFindNode(h, "fe3a-comp-B").text; got != "B:B2:1" {
			t.Fatalf("revived row B did not update after vB.Set: got %q, want B:B2:1", got)
		}
	})

	t.Run("SavedBuiltFirstOverwriteLockAcrossMultiPassFailure", func(t *testing.T) {
		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "A", text: "a"},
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
				ForEach(m, func(_ *Cx, it fe3aRowItem) Element {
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

func TestForEach3AWithThemeAndOuterOutputClosureSwapDetection(t *testing.T) {
	t.Run("WithThemeLocalCallbackRerunTriggersClosureSwapAfterReset", func(t *testing.T) {
		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
			fe3aRowItem{key: "r1", text: "one"},
		)
		dark := DarkTheme()
		captureVer := 1
		fail := false
		rowBuilds := map[string]int{}

		// Without Value reads inside WithTheme closure, Frame 2 rebuilding e.el after failure
		// re-executes WithTheme's callback; effective local gen detects closure swap.
		root := newView(func(cx *Cx) Element {
			themed := WithTheme(dark, func(*Cx) Element {
				ver := captureVer
				return Div().ID("box").Child(
					ForEach(m, func(_ *Cx, it fe3aRowItem) Element {
						rowBuilds[it.key]++
						return Text(fmt.Sprintf("%s:v%d", it.text, ver)).ID("lbl")
					}).ID("fe"),
				)
			})
			col := Div().ID("root").Column().Child(themed)
			if fail {
				col.Child(Canvas(func(*Painter) { panic("boom themed fe3a") }).Size(10))
			}
			return col
		})

		h := headless(t, root)
		noErrors(t, h)
		if got := truthFindNode(h, "lbl").text; got != "zero:v1" {
			t.Fatalf("initial text = %q, want zero:v1", got)
		}

		// Clean Model.Insert WITHOUT outer WithTheme re-run must keep r0 builds at 0.
		r0BeforeInsert := rowBuilds["r0"]
		h.do(func() { m.Insert(2, fe3aRowItem{key: "r2", text: "two"}) })
		h.Settle()
		noErrors(t, h)
		if !h.w.verifyNotify && rowBuilds["r0"] != r0BeforeInsert {
			t.Fatalf("Model.Insert inside WithTheme rebuilt untouched r0: %d -> %d", r0BeforeInsert, rowBuilds["r0"])
		}

		// Now abort a frame (clears e.build), bump captureVer without dirtying root, then recover:
		// rebuilding e.el re-evaluates WithTheme callback, so ForEach detects closure swap and updates to v2.
		update(h, root, func() {
			fail = true
			captureVer = 2
		})
		if len(h.Errors()) == 0 {
			t.Fatal("expected failure")
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		update(h, root, func() {
			fail = false
			captureVer = 2
		})
		noErrors(t, h)
		if got := truthFindNode(h, "lbl").text; got != "zero:v2" {
			t.Fatalf("WithTheme closure swap after failure kept stale row: %q, want zero:v2", got)
		}
	})

	t.Run("PreAttemptRowValueDirtyPreservedAcrossFailureWhileCleanSiblingUnrebuilt", func(t *testing.T) {
		var rowVal Value[string]
		rowVal.Set("before")
		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
			fe3aRowItem{key: "r1", text: "one"},
		)
		rowBuilds := map[string]int{}
		fail := false

		listView := newView(func(cx *Cx) Element {
			return Div().ID("list-col").Column().Child(
				ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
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
