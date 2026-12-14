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

		// Without Value reads inside WithTheme closure or root invalidation, Frame 2 rebuilding
		// root e.el after faultView failure keeps root e.output unchanged while localCallbackGen detects closure swap.
		faultView := newView(func(cx *Cx) Element {
			if fail {
				return Canvas(func(*Painter) { panic("boom themed fe3a") }).Size(10)
			}
			return Div().ID("fault-ok").Size(10)
		})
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
		h.do(func() { m.Insert(2, fe3aRowItem{key: "r2", text: "two"}) })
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

type fe3aValueComp struct {
	ver        *Value[int]
	captured   *int
	m          *Model[fe3aRowItem]
	rowCounter *int
}

func (fe3aValueComp) isElement() {}
func (fe3aValueComp) component() {}

func (c fe3aValueComp) Build(cx *Cx) Element {
	v := c.ver.Get(cx)
	capV := *c.captured
	return Div().ID("val-comp-box").Child(
		ForEach(c.m, func(_ *Cx, it fe3aRowItem) Element {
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
		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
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
				fe3aValueComp{ver: &ver, captured: &captured, m: m, rowCounter: &rowBuilds},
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
		innerModel := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "i0", text: "item"},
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
						ForEach(innerModel, func(_ *Cx, it fe3aRowItem) Element {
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
	faultComp := &fe3aFaultComp{fail: &fail}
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

type fe3aStaticTrackedComp struct {
	ComponentBase
	id     string
	val    *Value[string]
	suffix string
}

func (c *fe3aStaticTrackedComp) Build(cx *Cx) Element {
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

		m := NewModel(func(it fe3aRowItem) string { return it.key },
			fe3aRowItem{key: "r0", text: "zero"},
		)
		keepBuilds := 0
		keepComp := &fe3aTrackedComp{id: "keep", val: &vKeep, builds: &keepBuilds}
		attachDead := false
		fail := false
		var deadComp *fe3aTrackedComp

		root := newView(func(cx *Cx) Element {
			col := Div().ID("root").Column().Child(
				ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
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

		// Repeated fail -> recover loop attaching transient pointer child components inside row R1.
		for iter := range 4 {
			deadBuilds := 0
			deadComp = &fe3aTrackedComp{id: fmt.Sprintf("dead-%d", iter), val: &vDead, builds: &deadBuilds}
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
		if got := truthFindNode(h, "fe3a-comp-keep").text; got != "keep:k2:1" {
			t.Fatalf("keepComp lost subscription after loop: got %q", got)
		}
	})

	t.Run("LargeBatchRollbackRestoresAllRowsWithoutQuadraticScan", func(t *testing.T) {
		const nRows = 1000
		items := make([]fe3aRowItem, nRows)
		for i := range nRows {
			items[i] = fe3aRowItem{key: fmt.Sprintf("k%04d", i), text: "row"}
		}
		m := NewModel(func(it fe3aRowItem) string { return it.key }, items...)
		var rowVal, childVal Value[string]
		var failVal Value[bool]
		rowVal.Set("v0")
		childVal.Set("c0")
		failVal.Set(false)

		children := make([]*fe3aStaticTrackedComp, nRows)
		for i := range nRows {
			children[i] = &fe3aStaticTrackedComp{id: items[i].key, val: &childVal}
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
				ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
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

type fe3aHostComp struct {
	ComponentBase
	hostVer *Value[int]
	memoVer *Value[int]
	rowVal  *Value[string]
	model   *Model[fe3aRowItem]
	builds  *int
}

func (c *fe3aHostComp) Build(cx *Cx) Element {
	*c.builds++
	hv := c.hostVer.Get(cx)
	return Div().ID("host-box").Column().Child(
		Text(fmt.Sprintf("host:%d", hv)).ID("host-txt"),
		Memo("host-memo", func(cx *Cx) Element {
			return Text(fmt.Sprintf("hm:%d:%d", hv, c.memoVer.Get(cx))).ID("hm-txt")
		}),
		ForEach(c.model, func(cx *Cx, it fe3aRowItem) Element {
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

	m := NewModel(func(it fe3aRowItem) string { return it.key }, fe3aRowItem{key: "r0", text: "zero"})
	hostBuilds := 0
	host := &fe3aHostComp{
		hostVer: &hostVer,
		memoVer: &memoVer,
		rowVal:  &rowVal,
		model:   m,
		builds:  &hostBuilds,
	}
	rootRenders := 0
	faultView := newView(func(cx *Cx) Element {
		if failVal.Get(cx) {
			return Canvas(func(*Painter) { panic("boom nested host rollback") }).Size(10)
		}
		return Div().ID("fault-ok").Size(10)
	})
	root := newView(func(cx *Cx) Element {
		rootRenders++
		return Div().ID("root").Column().Child(host, Embed(faultView))
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	renders0 := rootRenders

	// Repeatedly trigger Host rebuild (retiring H_k -> H_{k+1}) without re-rendering root,
	// forcing nested ForEach & Skip to restore against retired H_k before sibling panic + recovery.
	for iter := range 4 {
		var retiredHostOut uint64
		h.do(func() {
			e := h.w.views[root]
			retiredHostOut = e.comps[host].output
			hostVer.Set(iter + 2)
			failVal.Set(true)
		})
		h.Settle()
		if len(h.Errors()) == 0 {
			t.Fatalf("iter %d: expected faultView panic", iter)
		}
		h.mu.Lock()
		h.errs = nil
		h.mu.Unlock()

		var leakErr string
		h.do(func() {
			if !h.w.verifyNotify && rootRenders != renders0 {
				leakErr = fmt.Sprintf("iter %d: root View unexpectedly re-rendered (%d -> %d)", iter, renders0, rootRenders)
				return
			}
			e := h.w.views[root]
			if grp := h.w.componentChildren[e][retiredHostOut]; len(grp) != 0 {
				leakErr = fmt.Sprintf("iter %d: rollback resurrected retired host group %d in componentChildren: %v", iter, retiredHostOut, grp)
				return
			}
		})
		if leakErr != "" {
			t.Fatal(leakErr)
		}

		h.do(func() {
			failVal.Set(false)
			memoVer.Set(20 + iter)
			rowVal.Set(fmt.Sprintf("v%d", iter+2))
		})
		h.Settle()
		noErrors(t, h)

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

	if got := truthFindNode(h, "host-txt").text; got != "host:5" {
		t.Fatalf("host text = %q, want host:5", got)
	}
	if got := truthFindNode(h, "hm-txt").text; got != "hm:5:23" {
		t.Fatalf("nested Memo text = %q, want hm:5:23", got)
	}
	if got := truthFindNode(h, "fe-txt").text; got != "r0:5:v5" {
		t.Fatalf("nested ForEach text = %q, want r0:5:v5", got)
	}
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
	if got := truthFindNode(h, "root/list-col/fe/r0/lbl").text; got != "after-overflow" {
		t.Fatalf("overflow recovery text = %q, want after-overflow", got)
	}
}

func TestForEachPathStepRollbackPreservesWithThemeLocalGen(t *testing.T) {
	m := NewModel(func(it fe3aRowItem) string { return it.key }, fe3aRowItem{key: "r0", text: "zero"})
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
					ForEach(m, func(cx *Cx, it fe3aRowItem) Element {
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
		m.Insert(1, fe3aRowItem{key: "r1", text: "one"})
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
