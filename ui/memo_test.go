package ui

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func memoNoErrors(t *testing.T, h *Headless) {
	t.Helper()
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func memoNoNewErrors(t *testing.T, h *Headless, before int) {
	t.Helper()
	if errs := h.Errors(); len(errs) != before {
		t.Fatalf("unexpected new errors (had %d): %v", before, errs[before:])
	}
}

func TestMemoStructureSizes(t *testing.T) {
	t.Logf("valueRead=%d skipSlot=%d skipSlotKey=%d skipEnvSnapshot=%d",
		unsafe.Sizeof(valueRead{}), unsafe.Sizeof(skipSlot{}), unsafe.Sizeof(skipSlotKey{}), unsafe.Sizeof(skipEnvSnapshot{}))
	if got := unsafe.Sizeof(valueRead{}); got != 32 {
		t.Fatalf("valueRead size = %d, want 32", got)
	}
}

func TestMemoBasicSkipAndKeys(t *testing.T) {
	tick := 0
	keyA := "alpha"
	keyB := 0
	buildsA, buildsB, buildsEmpty := 0, 0, 0
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Text(fmt.Sprint(tick)).ID("tick"),
			Memo(keyA, func(cx *Cx) Element {
				if !cx.w.rechecking {
					buildsA++
				}
				return Text("A:" + keyA).ID("a")
			}),
			Memo(keyB, func(cx *Cx) Element {
				if !cx.w.rechecking {
					buildsB++
				}
				return Text(fmt.Sprintf("B:%d", keyB)).ID("b")
			}),
			Memo("", func(cx *Cx) Element {
				if !cx.w.rechecking {
					buildsEmpty++
				}
				return Text("empty").ID("empty")
			}),
		)
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if buildsA != 1 || buildsB != 1 || buildsEmpty != 1 {
		t.Fatalf("initial builds = (%d,%d,%d), want (1,1,1)", buildsA, buildsB, buildsEmpty)
	}

	// Re-render parent without changing Memo keys: Memo callbacks do not run.
	h.Run(func(*App) { tick = 1; h.w.invalidate(root) })
	memoNoErrors(t, h)
	if got := presentedNode(h, "root/tick").text; got != "1" {
		t.Fatalf("tick = %q, want 1", got)
	}
	if buildsA != 1 || buildsB != 1 || buildsEmpty != 1 {
		t.Fatalf("after parent rerender builds = (%d,%d,%d), want (1,1,1)", buildsA, buildsB, buildsEmpty)
	}

	// Change only keyB from zero value 0 to 1.
	h.Run(func(*App) { tick = 2; keyB = 1; h.w.invalidate(root) })
	memoNoErrors(t, h)
	if buildsA != 1 || buildsB != 2 || buildsEmpty != 1 {
		t.Fatalf("after keyB change builds = (%d,%d,%d), want (1,2,1)", buildsA, buildsB, buildsEmpty)
	}
	if got := presentedNode(h, "root/b").text; got != "B:1" {
		t.Fatalf("b text = %q, want B:1", got)
	}

	// Struct composite key works cleanly.
	type pair struct {
		id  int
		tag string
	}
	pk := pair{id: 1, tag: "x"}
	pBuilds := 0
	pRoot := newView(func(*Cx) Element {
		return Div().Child(Memo(pk, func(cx *Cx) Element {
			if !cx.w.rechecking {
				pBuilds++
			}
			return Text(pk.tag).ID("p")
		}))
	})
	hp := headless(t, pRoot)
	memoNoErrors(t, hp)
	hp.Run(func(*App) { hp.w.invalidate(pRoot) })
	if pBuilds != 1 {
		t.Fatalf("composite key builds = %d, want 1", pBuilds)
	}
	hp.Run(func(*App) { pk.tag = "y"; hp.w.invalidate(pRoot) })
	if pBuilds != 2 || presentedNode(hp, "p").text != "y" {
		t.Fatalf("composite key update builds=%d text=%q", pBuilds, presentedNode(hp, "p").text)
	}
}

func TestMemoNilAndInvalidKeys(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("Memo(key, nil) did not panic")
		}
	}()
	_ = Memo("ok", nil)
}

func TestMemoInvalidKeyFrameRollbackAndCleanup(t *testing.T) {
	// Start valid, then supply an uncomparable dynamic key and a NaN key in turn.
	var key any = "good"
	builds := 0
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(Memo(key, func(cx *Cx) Element {
			if !cx.w.rechecking {
				builds++
			}
			return Text(fmt.Sprint(key)).ID("item")
		}))
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if builds != 1 || presentedNode(h, "root/item").text != "good" {
		t.Fatalf("initial builds=%d text=%q", builds, presentedNode(h, "root/item").text)
	}

	// Slice inside any panics during build and preserves the presented frame.
	h.Run(func(*App) { key = []int{1, 2}; h.w.invalidate(root) })
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "comparable") {
		t.Fatalf("uncomparable key error = %v", errs)
	}
	if presentedNode(h, "root/item").text != "good" || builds != 1 {
		t.Fatalf("previous frame or builds corrupted: text=%q builds=%d", presentedNode(h, "root/item").text, builds)
	}

	// NaN inside any also fails cleanly before touching the slot.
	h.Run(func(*App) { key = math.NaN(); h.w.invalidate(root) })
	if errs := h.Errors(); len(errs) != 2 || !strings.Contains(errs[1].Error(), "equal itself") {
		t.Fatalf("NaN key error = %v", errs)
	}
	if presentedNode(h, "root/item").text != "good" {
		t.Fatalf("frame changed after NaN key: %q", presentedNode(h, "root/item").text)
	}

	// Recover with valid key; reusing the old key still skips without rebuilding!
	beforeErrs := len(h.Errors())
	h.Run(func(*App) { key = "good"; h.w.invalidate(root) })
	memoNoNewErrors(t, h, beforeErrs)
	if builds != 1 || presentedNode(h, "root/item").text != "good" {
		t.Fatalf("recovering with previous committed key rebuilt unnecessarily: builds=%d", builds)
	}

	// Typed NaN key (float64) and nil key in interface.
	var f float64 = math.NaN()
	fRoot := newView(func(*Cx) Element {
		return Memo(f, func(*Cx) Element { return Text("never") })
	})
	hf := NewHeadless(fRoot, HeadlessOptions{})
	defer hf.Close()
	if errs := hf.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "equal itself") {
		t.Fatalf("float64 NaN error = %v", errs)
	}

	var nilKey any = nil
	nBuilds := 0
	nRoot := newView(func(*Cx) Element {
		return Div().Child(Memo(nilKey, func(cx *Cx) Element {
			if !cx.w.rechecking {
				nBuilds++
			}
			return Text("nil-ok").ID("k")
		}))
	})
	hn := headless(t, nRoot)
	memoNoErrors(t, hn)
	hn.Run(func(*App) { hn.w.invalidate(nRoot) })
	memoNoErrors(t, hn)
	if nBuilds != 1 || presentedNode(hn, "k").text != "nil-ok" {
		t.Fatalf("nil any key builds=%d text=%q", nBuilds, presentedNode(hn, "k").text)
	}
}

func TestMemoNilSiblingsNestedAndDepthLimit(t *testing.T) {
	showFirst := false
	firstBuilds, secondBuilds := 0, 0
	k1, k2 := "1", "2"
	root := newView(func(*Cx) Element {
		return Div().ID("box").Column().Child(
			Memo(k1, func(cx *Cx) Element {
				if !cx.w.rechecking {
					firstBuilds++
				}
				if !showFirst {
					return nil
				}
				return Text("first:" + k1).ID("first")
			}),
			Memo(k2, func(cx *Cx) Element {
				if !cx.w.rechecking {
					secondBuilds++
				}
				return Text("second:" + k2).ID("second")
			}),
		)
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if firstBuilds != 1 || secondBuilds != 1 || len(h.w.skipSlots) != 2 {
		t.Fatalf("slots=%d builds=(%d,%d)", len(h.w.skipSlots), firstBuilds, secondBuilds)
	}

	// Parent re-render skips both without colliding on index even though first returned nil.
	h.Run(func(*App) { h.w.invalidate(root) })
	memoNoErrors(t, h)
	if firstBuilds != 1 || secondBuilds != 1 {
		t.Fatalf("nil sibling did not skip: (%d,%d)", firstBuilds, secondBuilds)
	}

	// Direct Memo nesting and partial rebuild of inner Value without rebuilding outer Memo.
	var innerVal Value[string]
	innerVal.Set("v0")
	outerBuilds, innerBuilds := 0, 0
	outerK, innerK := "outer", "inner"
	nRoot := newView(func(*Cx) Element {
		return Div().ID("top").Child(
			Memo(outerK, func(cx *Cx) Element {
				if !cx.w.rechecking {
					outerBuilds++
				}
				return Memo(innerK, func(cx *Cx) Element {
					if !cx.w.rechecking {
						innerBuilds++
					}
					return Text(innerVal.Get(cx)).ID("leaf")
				})
			}),
		)
	})
	hn := headless(t, nRoot)
	memoNoErrors(t, hn)
	if outerBuilds != 1 || innerBuilds != 1 || presentedNode(hn, "top/leaf").text != "v0" {
		t.Fatalf("nested initial (%d,%d)", outerBuilds, innerBuilds)
	}
	hn.Run(func(*App) { innerVal.Set("v1") })
	memoNoErrors(t, hn)
	if outerBuilds != 1 || innerBuilds != 2 || presentedNode(hn, "top/leaf").text != "v1" {
		t.Fatalf("inner Value update rebuilt outer=%d inner=%d text=%q", outerBuilds, innerBuilds, presentedNode(hn, "top/leaf").text)
	}
	hn.Run(func(*App) { hn.w.invalidate(nRoot) })
	memoNoErrors(t, hn)
	if outerBuilds != 1 || innerBuilds != 2 {
		t.Fatalf("parent rerender after path rebuild rebuilt (%d,%d)", outerBuilds, innerBuilds)
	}

	// Exceeding maxComponentDepth reports frame error.
	var rec func(depth int) Element
	rec = func(depth int) Element {
		return Memo(depth, func(*Cx) Element {
			return rec(depth + 1)
		})
	}
	rView := newView(func(*Cx) Element { return rec(0) })
	hr := NewHeadless(rView, HeadlessOptions{})
	defer hr.Close()
	if errs := hr.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "recursive Build") {
		t.Fatalf("recursive Memo error = %v", errs)
	}
}

func TestMemoValuesDerivedKeySelectorAndKeyedState(t *testing.T) {
	type memoCounterState struct {
		inited bool
		tag    string
	}
	var count Value[int]
	var selected Value[SelectedKey[string]]
	sel := NewKeySelector(&selected)
	doubled := Derive(func(at ReadContext) int { return count.Get(at) * 2 })
	show := true
	parentTick := 0
	builds := 0
	var capturedState *memoCounterState

	root := newView(func(*Cx) Element {
		d := Div().ID("wrap").Column().Child(Text(fmt.Sprint(parentTick)).ID("ptick"))
		if show {
			d.Child(Memo("row-1", func(cx *Cx) Element {
				if !cx.w.rechecking {
					builds++
				}
				st := KeyedState[memoCounterState](cx, "box")
				if !st.inited {
					st.inited = true
					st.tag = "kept"
				}
				capturedState = st
				return Text(fmt.Sprintf("%d:%d:%v:%s", count.Get(cx), doubled.Get(cx), sel.IsSelected(cx, "row-1"), st.tag)).ID("row")
			}))
		}
		return d
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if got := presentedNode(h, "wrap/row").text; got != "0:0:false:kept" {
		t.Fatalf("initial = %q", got)
	}
	firstState := capturedState

	// Parent re-render skips Memo while keeping Value/Derived/KeySelector subscriptions and KeyedState!
	h.Run(func(*App) { parentTick = 1; h.w.invalidate(root) })
	memoNoErrors(t, h)
	if builds != 1 || presentedNode(h, "wrap/row").text != "0:0:false:kept" {
		t.Fatalf("parent rerender rebuilt: builds=%d text=%q", builds, presentedNode(h, "wrap/row").text)
	}

	// Updating Value rebuilds only the Memo via path and reuses the same KeyedState entry.
	h.Run(func(*App) { count.Set(3) })
	memoNoErrors(t, h)
	if builds != 2 || capturedState != firstState || presentedNode(h, "wrap/row").text != "3:6:false:kept" {
		t.Fatalf("value update: builds=%d sameState=%v text=%q", builds, capturedState == firstState, presentedNode(h, "wrap/row").text)
	}

	// Selecting matching key wakes only the Memo.
	h.Run(func(*App) {
		sk, err := NewSelectedKey("row-1")
		if err != nil {
			t.Fatal(err)
		}
		selected.Set(sk)
	})
	memoNoErrors(t, h)
	if builds != 3 || capturedState != firstState || presentedNode(h, "wrap/row").text != "3:6:true:kept" {
		t.Fatalf("selector update: builds=%d sameState=%v text=%q", builds, capturedState == firstState, presentedNode(h, "wrap/row").text)
	}

	// Removing Memo releases skipSlot, Value/Selector subscriptions and KeyedState on commit.
	h.Run(func(*App) { show = false; h.w.invalidate(root) })
	memoNoErrors(t, h)
	if len(h.w.skipSlots) != 0 || valueSubscriberCount(&count.source) != 0 || valueSubscriberCount(&selected.source) != 0 || len(h.w.keyed) != 0 {
		t.Fatalf("after removal leaked: slots=%d countSubs=%d selSubs=%d keyed=%d",
			len(h.w.skipSlots), valueSubscriberCount(&count.source), valueSubscriberCount(&selected.source), len(h.w.keyed))
	}
}

func TestMemoEnvironmentDependenciesAndReplay(t *testing.T) {
	day1 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	day2 := day1.Add(24 * time.Hour)
	sizeBuilds, scaleBuilds, dirBuilds, themeBuilds, motionBuilds, tbBuilds, calBuilds := 0, 0, 0, 0, 0, 0, 0
	var radioVal string = "a"

	root := newView(func(cx *Cx) Element {
		return Div().ID("env").Column().Child(
			Memo("size", func(cx *Cx) Element {
				if !cx.w.rechecking {
					sizeBuilds++
				}
				s := cx.WindowSize()
				return Text(fmt.Sprintf("%v:%v", s.Width, s.Height)).ID("size")
			}),
			Memo("scale", func(cx *Cx) Element {
				if !cx.w.rechecking {
					scaleBuilds++
				}
				sz := cx.MeasureText("hello", TextStyle{Size: 14})
				return Text(fmt.Sprintf("%.1f", sz.Width)).ID("scale")
			}),
			Memo("dir", func(cx *Cx) Element {
				if !cx.w.rechecking {
					dirBuilds++
				}
				return Text(fmt.Sprint(cx.LayoutDirection())).ID("dir")
			}),
			Memo("theme", func(cx *Cx) Element {
				if !cx.w.rechecking {
					themeBuilds++
				}
				return Text(fmt.Sprintf("%v", cx.Theme().Accent)).ID("theme")
			}),
			Memo("motion", func(cx *Cx) Element {
				if !cx.w.rechecking {
					motionBuilds++
				}
				return Text(fmt.Sprintf("motion:%v", cx.ReducedMotion())).ID("motion")
			}),
			Memo("tb", func(cx *Cx) Element {
				if !cx.w.rechecking {
					tbBuilds++
				}
				return Text(fmt.Sprintf("%v", cx.TitleBarArea().Height)).ID("tb")
			}),
			Memo("cal", func(cx *Cx) Element {
				if !cx.w.rechecking {
					calBuilds++
				}
				return Calendar("cal", Date{})
			}),
			RadioGroup("rg", radioVal).OnSelect(func(_ *Cx, v string) { radioVal = v }).Child(
				Memo("radio", func(*Cx) Element {
					return Radio("a", "a").Text("A")
				}),
			),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
	defer h.Close()
	memoNoErrors(t, h)
	h.Run(func(a *App) {
		c := day1
		a.clock = &c
		a.refreshCalendarZone()
	})
	memoNoErrors(t, h)

	// Re-render parent view: env-reading Memos skip (and must replay view deps!),
	// while Calendar still lowers outside Memo skip and keeps its live calendar subscription.
	h.Run(func(*App) { h.w.invalidate(root) })
	memoNoErrors(t, h)
	if sizeBuilds != 1 || scaleBuilds != 1 || dirBuilds != 1 || themeBuilds != 1 || motionBuilds != 1 || tbBuilds != 1 || calBuilds != 1 {
		t.Fatalf("unexpected rebuild after plain rerender: size=%d scale=%d dir=%d theme=%d motion=%d tb=%d cal=%d",
			sizeBuilds, scaleBuilds, dirBuilds, themeBuilds, motionBuilds, tbBuilds, calBuilds)
	}
	if h.w.calendar == nil || len(h.w.calendar.live.views) != 1 || h.w.calendar.live.day != DateFromTime(day1) {
		t.Fatalf("calendar subscription missing after skipped rerender: cal=%+v", h.w.calendar)
	}
	deps := h.w.views[root].windowDeps
	if deps&viewDepWindowSize == 0 || deps&viewDepWindowScale == 0 || deps&viewDepTitleBarArea == 0 {
		t.Fatalf("view dep replay missing: size=%v scale=%v tb=%v",
			deps&viewDepWindowSize != 0, deps&viewDepWindowScale != 0, deps&viewDepTitleBarArea != 0)
	}

	// Advancing the civil date updates Calendar inside Memo cleanly without false view reuse.
	h.Run(func(a *App) {
		c := day2
		a.clock = &c
		a.refreshCalendarZone()
	})
	memoNoErrors(t, h)
	if h.w.calendar == nil || h.w.calendar.live.day != DateFromTime(day2) {
		t.Fatalf("calendar failed to refresh across skipped Memo: got %v, want %v", h.w.calendar.live.day, DateFromTime(day2))
	}

	// Window resize after a skipped frame must invalidate only size-reading Memo.
	h.Resize(640, 480, 1)
	memoNoErrors(t, h)
	if sizeBuilds != 2 || presentedNode(h, "env/size").text != "640:480" {
		t.Fatalf("resize did not rebuild size Memo: sizeBuilds=%d text=%q", sizeBuilds, presentedNode(h, "env/size").text)
	}
	if themeBuilds != 1 || dirBuilds != 1 {
		t.Fatalf("resize rebuilt unrelated Memos: theme=%d dir=%d", themeBuilds, dirBuilds)
	}

	// Scale change rebuilds scale Memo.
	h.Resize(640, 480, 2)
	memoNoErrors(t, h)
	if scaleBuilds != 2 {
		t.Fatalf("scale change did not rebuild scale Memo: scaleBuilds=%d", scaleBuilds)
	}

	// Theme, Language, ReducedMotion all invalidate env Memos properly.
	h.Run(func(a *App) {
		th := DarkTheme()
		a.SetTheme(th)
	})
	memoNoErrors(t, h)
	if themeBuilds != 2 || motionBuilds != 2 {
		t.Fatalf("SetTheme failed to rebuild env Memos: theme=%d motion=%d", themeBuilds, motionBuilds)
	}

	h.Run(func(a *App) { a.SetLang("ja") })
	memoNoErrors(t, h)
	if themeBuilds != 3 || motionBuilds != 3 {
		t.Fatalf("SetLang failed to rebuild env Memos: theme=%d motion=%d", themeBuilds, motionBuilds)
	}

	themeBefore, dirBefore, sizeBefore := themeBuilds, dirBuilds, sizeBuilds
	h.Run(func(a *App) { a.SetReducedMotionOverride(true) })
	memoNoErrors(t, h)
	h.Run(func(a *App) { a.SetReducedMotionOverride(false) })
	memoNoErrors(t, h)
	if motionBuilds != 5 {
		t.Fatalf("SetReducedMotionOverride rebuild count: motionBuilds=%d, want 5", motionBuilds)
	}
	if themeBuilds != themeBefore || dirBuilds != dirBefore || sizeBuilds != sizeBefore {
		t.Fatalf("unsubscribed Memos rebuilt on ReducedMotion change: theme=%d->%d dir=%d->%d size=%d->%d",
			themeBefore, themeBuilds, dirBefore, dirBuilds, sizeBefore, sizeBuilds)
	}

	// LayoutDirection change rebuilds dir Memo.
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	memoNoErrors(t, h)
	if dirBuilds < 2 {
		t.Fatalf("layout direction change did not rebuild dir Memo: dirBuilds=%d", dirBuilds)
	}

	// Outer RadioGroup change updates checked radio inside skipped Memo.
	if n := h.Find("env/rg/a"); n == nil || n.Checked == nil || !*n.Checked {
		t.Fatalf("radio a should initially be selected: %+v", n)
	}
	h.Run(func(*App) { radioVal = "b"; h.w.invalidate(root) })
	memoNoErrors(t, h)
	if n := h.Find("env/rg/a"); n == nil || n.Checked == nil || *n.Checked {
		t.Fatalf("radio a stayed selected after outer RadioGroup changed to b: %+v", n)
	}
}

func TestMemoFrameFailureRollback(t *testing.T) {
	failFrame := false
	key := "k1"
	var count Value[int]
	type kState struct {
		inited bool
		tag    string
	}
	builds := 0
	root := newView(func(*Cx) Element {
		col := Div().ID("r").Column().Child(
			Memo(key, func(cx *Cx) Element {
				if !cx.w.rechecking {
					builds++
				}
				st := KeyedState[kState](cx, "ks")
				if !st.inited {
					st.inited = true
					st.tag = "live"
				}
				return Text(fmt.Sprintf("%s:%d:%s", key, count.Get(cx), st.tag)).ID("m")
			}),
		)
		if failFrame {
			col.Child(Div().ID("dup"), Div().ID("dup")) // duplicate ID triggers deterministic frame error
		}
		return col
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if builds != 1 || presentedNode(h, "r/m").text != "k1:0:live" {
		t.Fatalf("initial builds=%d text=%q", builds, presentedNode(h, "r/m").text)
	}

	// Fail a frame that changed key to "k2": committed snapshot must remain "k1"!
	h.Run(func(*App) { key = "k2"; failFrame = true; h.w.invalidate(root) })
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("expected frame error")
	}
	if got := presentedNode(h, "r/m").text; got != "k1:0:live" {
		t.Fatalf("after failed frame text = %q, want k1:0:live", got)
	}

	// Fix frame error while keeping key = "k2": must NOT skip using aborted k2 attempt!
	beforeErrs := len(h.Errors())
	h.Run(func(*App) { failFrame = false; h.w.invalidate(root) })
	memoNoNewErrors(t, h, beforeErrs)
	if builds != 3 || presentedNode(h, "r/m").text != "k2:0:live" {
		t.Fatalf("after recovery builds=%d text=%q, want builds=3 text=k2:0:live", builds, presentedNode(h, "r/m").text)
	}
}

func TestMemoVerifyDetectsStaleSkipAndAllowsField(t *testing.T) {
	// 1. Stale closure capture must be detected in BOTH verifyIncremental and verifyNotify.
	for _, opts := range []struct {
		name string
		opts HeadlessOptions
	}{
		{"incremental", HeadlessOptions{verifyIncremental: true}},
		{"notify", HeadlessOptions{verifyNotify: true}},
	} {
		t.Run(opts.name, func(t *testing.T) {
			secret := "v1"
			root := newView(func(*Cx) Element {
				return Div().Child(Memo("const-key", func(*Cx) Element {
					return Text(secret).ID("t")
				}))
			})
			h := NewHeadless(root, opts.opts)
			defer h.Close()
			memoNoErrors(t, h)

			h.Run(func(*App) { secret = "v2"; h.w.invalidate(root) })
			if errs := h.Errors(); len(errs) == 0 {
				t.Fatalf("%s failed to detect stale Memo skip", opts.name)
			}
		})
	}

	// 2. Field inside Memo builds and skips cleanly without false positives under BOTH checks.
	var text Value[string]
	text.Set("hello")
	fieldVal := "world"
	fieldRoot := newView(func(*Cx) Element {
		return Div().ID("froot").Column().Child(Memo("field", func(cx *Cx) Element {
			return Div().ID("fc").Column().Child(
				Text(text.Get(cx)).ID("fv"),
				Field("Name", TextField("in", fieldVal).OnChange(func(_ *Cx, s string) { fieldVal = s })),
			)
		}))
	})
	hf := NewHeadless(fieldRoot, HeadlessOptions{verifyIncremental: true, verifyNotify: true})
	defer hf.Close()
	memoNoErrors(t, hf)
	hf.Run(func(*App) { hf.w.invalidate(fieldRoot) })
	memoNoErrors(t, hf)

	// Closing window clears all skipSlots and subscriptions cleanly.
	hf.Run(func(*App) { hf.w.closeRuntime() })
	if len(hf.w.skipSlots) != 0 || valueSubscriberCount(&text.source) != 0 {
		t.Fatalf("window close retained state: slots=%d subs=%d", len(hf.w.skipSlots), valueSubscriberCount(&text.source))
	}
}

func TestMemoOverlayDegradesCleanly(t *testing.T) {
	open := true
	builds := 0
	key := "layer-k"
	root := newView(func(*Cx) Element {
		d := Div().ID("main")
		if open {
			d.Child(Anchored(Div().ID("pop").Child(
				Memo(key, func(cx *Cx) Element {
					if !cx.w.rechecking {
						builds++
					}
					return Text("overlay:" + key).ID("ov")
				}),
			)))
		}
		return d
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	if builds != 1 || presentedNode(h, "main/pop/ov").text != "overlay:layer-k" {
		t.Fatalf("overlay memo builds=%d node=%v", builds, presentedNode(h, "main/pop/ov"))
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	memoNoErrors(t, h)
	if len(h.w.skipSlots) != 0 || builds != 2 {
		t.Fatalf("overlay memo should not create skip slot: slots=%d builds=%d", len(h.w.skipSlots), builds)
	}
}

func TestMemoRandomChanges(t *testing.T) {
	for _, seed := range []int64{1, 7, 42} {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			type rowState struct {
				key   int
				local Value[int]
				alive bool
			}
			rows := make([]rowState, 12)
			for i := range rows {
				rows[i].key = i
				rows[i].alive = i < 8
			}
			type rowMemoKey struct {
				idx int
				key int
			}
			var root *viewFunc
			root = newView(func(cx *Cx) Element {
				col := Div().ID("list").Column()
				for i := range rows {
					if !rows[i].alive {
						continue
					}
					idx := i
					k := rows[idx].key
					col.Child(Memo(rowMemoKey{idx: idx, key: k}, func(cx *Cx) Element {
						v := rows[idx].local.Get(cx)
						return Text(fmt.Sprintf("%d:%d:%d", idx, k, v)).ID(fmt.Sprintf("r%d", idx))
					}))
				}
				return col
			})
			h := headless(t, root)
			memoNoErrors(t, h)

			checkOracle := func() {
				t.Helper()
				for i := range rows {
					n := h.w.presented.byID.get(fmt.Sprintf("list/r%d", i))
					if !rows[i].alive {
						if n != nil {
							t.Fatalf("seed %d: dead row %d still presented", seed, i)
						}
						continue
					}
					want := fmt.Sprintf("%d:%d:%d", i, rows[i].key, rows[i].local.value)
					if n == nil || n.text != want {
						t.Fatalf("seed %d: row %d got %v, want %q", seed, i, n, want)
					}
				}
			}

			for step := range 120 {
				h.Run(func(*App) {
					switch rng.Intn(4) {
					case 0: // Mutate a Memo key and rerender parent.
						idx := rng.Intn(len(rows))
						rows[idx].key += rng.Intn(3) + 1
						h.w.invalidate(root)
					case 1: // Mutate internal Value without invalidating parent.
						idx := rng.Intn(len(rows))
						rows[idx].local.Set(step + 1)
					case 2: // Toggle row existence.
						idx := rng.Intn(len(rows))
						rows[idx].alive = !rows[idx].alive
						h.w.invalidate(root)
					case 3: // Parent rerender with no Memo key changes.
						h.w.invalidate(root)
					}
				})
				memoNoErrors(t, h)
				checkOracle()
			}

			h.Run(func(*App) {
				for i := range rows {
					rows[i].alive = false
				}
				h.w.invalidate(root)
			})
			memoNoErrors(t, h)
			if len(h.w.skipSlots) != 0 {
				t.Fatalf("seed %d: skipSlots=%d after clearing all rows", seed, len(h.w.skipSlots))
			}
			for i := range rows {
				if subs := valueSubscriberCount(&rows[i].local.source); subs != 0 {
					t.Fatalf("seed %d: row %d retained %d subscribers", seed, i, subs)
				}
			}
		})
	}
}

func TestMemoRelayoutReturnsToCommittedKey(t *testing.T) {
	key, width := "A", float32(40)
	var a, b Value[int]
	var built string
	root := newView(func(*Cx) Element {
		k := key
		return Div().Column().Child(
			Div().ID("sizer").Width(width).Height(10).OnSizeChange(func(*Cx, Size) {
				key = "A"
			}),
			Memo(k, func(cx *Cx) Element {
				if !cx.w.rechecking {
					built += k
				}
				source := &a
				if k == "B" {
					source = &b
				}
				return Text(fmt.Sprint(k, source.Get(cx))).ID("out")
			}),
		)
	})
	h := headless(t, root)
	memoNoErrors(t, h)
	before := frames(h)
	built = ""
	h.Run(func(*App) {
		key, width = "B", 80
		h.w.invalidate(root)
	})
	memoNoErrors(t, h)
	if got := presentedNode(h, "out").text; got != "A0" || built != "BA" || frames(h) != before+1 {
		t.Fatalf("output %q, builds %q, frame delta %d, want A0, BA, 1", got, built, frames(h)-before)
	}
	if na, nb := valueSubscriberCount(&a.source), valueSubscriberCount(&b.source); na != 1 || nb != 0 {
		t.Fatalf("A/B subscribers = %d/%d, want 1/0", na, nb)
	}
	h.Run(func(*App) { h.w.invalidate(root) })
	memoNoErrors(t, h)
	if built != "BA" {
		t.Fatalf("settled key did not skip: %q", built)
	}
}

func TestMemoFailedRebuildRestoresKeyedStateOwner(t *testing.T) {
	key := "A"
	var state *int
	root := newView(func(*Cx) Element {
		k := key
		if k == "" {
			return Div()
		}
		d := Div().Child(Memo(k, func(cx *Cx) Element {
			name := "live"
			if k == "B" {
				name = "aborted"
			}
			p := KeyedState[int](cx, name)
			if !cx.w.rechecking {
				state = p
			}
			return Text(k).ID("out")
		}))
		if k == "B" {
			d.Child(Div().ID("out"))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{verifyNotify: true})
	t.Cleanup(h.Close)
	memoNoErrors(t, h)
	first := state
	change := func(k string) {
		h.Run(func(*App) { key = k; h.w.invalidate(root) })
	}
	for i := 1; i <= 2; i++ {
		change("B")
		if len(h.Errors()) != i || state == first {
			t.Fatalf("expected a failed candidate with different state: %v", h.Errors())
		}
	}
	change("A")
	memoNoNewErrors(t, h, 2)
	if len(h.w.keyed) != 1 {
		t.Fatalf("key count = %d, want only the live key", len(h.w.keyed))
	}
	for k, s := range h.w.keyed {
		if k.id != "live" || s.val != first || s.uses != 1 {
			t.Fatalf("wrong key after recovery: %q %p (want %p), uses %d", k.id, s.val, first, s.uses)
		}
	}
	change("C")
	memoNoNewErrors(t, h, 2)
	if state != first {
		t.Fatal("next rebuild lost the committed state")
	}
	change("")
	memoNoNewErrors(t, h, 2)
	if len(h.w.keyed) != 0 || len(h.w.keyedUses) != 0 || len(h.w.skipSlots) != 0 {
		t.Fatal("removing the recovered Memo retained its keys or slot")
	}
}

func TestMemoNilOutputReplacesCommittedTwin(t *testing.T) {
	show := true
	root := newView(func(*Cx) Element {
		return Div().Child(Memo(show, func(*Cx) Element {
			if show {
				return Text("visible").ID("out")
			}
			return nil
		}))
	})
	h := NewHeadless(root, HeadlessOptions{verifyIncremental: true})
	t.Cleanup(h.Close)
	memoNoErrors(t, h)
	h.Run(func(*App) { show = false; h.w.invalidate(root) })
	memoNoErrors(t, h)
	h.Run(func(*App) { h.w.invalidate(root) })
	memoNoErrors(t, h)
}
