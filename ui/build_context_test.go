package ui

import (
	"math"
	"reflect"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/text"
)

func TestBuildContextCOWZeroAllocAndNormalization(t *testing.T) {
	if set0 := newBuildContextSet(0); set0 != &defaultBuildContextSet || set0.root != nil {
		t.Fatalf("newBuildContextSet(0) = %+v, want &defaultBuildContextSet with nil root", set0)
	}
	set3 := newBuildContextSet(3)
	if set3.version != 3 || set3.root == nil || set3.root.stringsVersion != 3 || set3.root.toolbar != toolbarNone {
		t.Fatalf("newBuildContextSet(3) = %+v, want stringsVersion=3 toolbar=none", set3)
	}
	if (*App)(nil).buildContextSnapshot() != &defaultBuildContextSet {
		t.Fatalf("nil App.buildContextSnapshot() did not return &defaultBuildContextSet")
	}

	var nilCtx *buildContext
	if got := (&builder{}).withToolbar(toolbarNone); got != nil {
		t.Fatalf("empty builder.withToolbar(none) = %+v, want nil", got)
	}
	if got := nilCtx.toolbarContext(); got != toolbarNone {
		t.Fatalf("nil.toolbarContext() = %v, want toolbarNone", got)
	}

	bDefaultOnly := &builder{ctx: nil}
	tbOnly := bDefaultOnly.withToolbar(toolbarHorizontal)
	if tbOnly != defaultBuildContextSet.horizontal || tbOnly.toolbar != toolbarHorizontal {
		t.Fatalf("builder.withToolbar(horizontal) = %p (%+v), want shared default horizontal", tbOnly, tbOnly)
	}
	if got := bDefaultOnly.withToolbar(toolbarVertical); got != defaultBuildContextSet.vertical {
		t.Fatalf("builder.withToolbar(vertical) = %p (%+v), want shared default vertical", got, got)
	}
	bDefaultOnly.ctx = tbOnly
	if got := bDefaultOnly.withToolbar(toolbarHorizontal); got != tbOnly {
		t.Fatalf("same toolbar pointer changed: %p != %p", got, tbOnly)
	}
	if got := bDefaultOnly.withToolbar(toolbarNone); got != nil {
		t.Fatalf("resetting last non-zero field did not normalize to nil: %+v", got)
	}

	withStrings := set3.root
	tbAndStrings := withStrings.withToolbarForSet(toolbarVertical, &defaultBuildContextSet)
	if tbAndStrings == withStrings {
		t.Fatal("withToolbarForSet modified context in place instead of copy-on-write")
	}
	if withStrings.toolbar != toolbarNone || withStrings.stringsVersion != 3 {
		t.Fatalf("original context mutated: %+v", withStrings)
	}
	if tbAndStrings.toolbar != toolbarVertical || tbAndStrings.stringsVersion != 3 {
		t.Fatalf("derived context = %+v, want vertical + stringsVersion=3", tbAndStrings)
	}
	clearedTB := tbAndStrings.withToolbarForSet(toolbarNone, &defaultBuildContextSet)
	if clearedTB == nil || clearedTB.toolbar != toolbarNone || clearedTB.stringsVersion != 3 {
		t.Fatalf("clearing toolbar dropped stringsVersion: %+v", clearedTB)
	}

	// Immutable root/toolbar snapshots on App stay identical across queries at a fixed
	// stringsVersion and handle SetStrings changes without mutating earlier snapshots.
	app := newApp(nil, nil)
	snapDefault := app.buildContextSnapshot()
	if snapDefault != &defaultBuildContextSet || snapDefault.forToolbar(toolbarNone) != nil ||
		snapDefault.forToolbar(toolbarHorizontal) != defaultBuildContextSet.horizontal ||
		snapDefault.forToolbar(toolbarVertical) != defaultBuildContextSet.vertical {
		t.Fatalf("default snapshot unexpected: %+v", snapDefault)
	}
	app.SetStrings(Strings{Close: "Close1"})
	snap1 := app.buildContextSnapshot()
	if snap1 == snapDefault || snap1.version != 1 || snap1.forToolbar(toolbarNone) == nil {
		t.Fatalf("SetStrings snapshot1 = %+v, want version=1", snap1)
	}
	if app.buildContextSnapshot() != snap1 {
		t.Fatalf("buildContextSnapshot re-allocated for same stringsVersion")
	}
	prevSnap1Root := snap1.forToolbar(toolbarNone)
	app.SetStrings(Strings{Close: "Close2"})
	snap2 := app.buildContextSnapshot()
	if snap2 == snap1 || snap2.version != 2 || prevSnap1Root.stringsVersion != 1 {
		t.Fatalf("SetStrings snapshot2 = %+v (prev=%+v)", snap2, prevSnap1Root)
	}

	// Fallback path when stringsVersion was updated directly without SetStrings.
	manualApp := &App{stringsVersion: 9}
	manualSnapA := manualApp.buildContextSnapshot()
	manualSnapB := manualApp.buildContextSnapshot()
	if manualSnapA != manualSnapB || manualSnapA.version != 9 {
		t.Fatalf("manual stringsVersion snapshot = %+v vs %+v", manualSnapA, manualSnapB)
	}

	// Slow-path branches: non-snapshot *buildContext converging back onto snap1/default
	// and preserving reserved non-toolbar fields.
	customCopy := &buildContext{stringsVersion: 1}
	if got := customCopy.withToolbarForSet(toolbarHorizontal, snap1); got != snap1.horizontal {
		t.Fatalf("customCopy -> horizontal = %p, want shared snap1.horizontal %p", got, snap1.horizontal)
	}
	if got := customCopy.withToolbarForSet(toolbarVertical, snap1); got != snap1.vertical {
		t.Fatalf("customCopy -> vertical = %p, want shared snap1.vertical %p", got, snap1.vertical)
	}
	customCopyH := &buildContext{stringsVersion: 1, toolbar: toolbarHorizontal}
	if got := customCopyH.withToolbarForSet(toolbarNone, snap1); got != snap1.root {
		t.Fatalf("customCopyH -> none = %p, want shared snap1.root %p", got, snap1.root)
	}
	zeroCopyV := &buildContext{toolbar: toolbarVertical}
	if got := zeroCopyV.withToolbarForSet(toolbarNone, snap1); got != nil {
		t.Fatalf("zeroCopyV -> none = %+v, want nil", got)
	}
	if got := zeroCopyV.withToolbarForSet(toolbarHorizontal, snap1); got != defaultBuildContextSet.horizontal {
		t.Fatalf("zeroCopyV -> horizontal = %p, want default horizontal %p", got, defaultBuildContextSet.horizontal)
	}
	if got := nilCtx.withToolbarForSet(toolbarVertical, snap1); got != defaultBuildContextSet.vertical {
		t.Fatalf("nilCtx -> vertical = %p, want default vertical %p", got, defaultBuildContextSet.vertical)
	}
	navHoriz := (&builder{ctx: &buildContext{navCompact: true}}).withToolbar(toolbarHorizontal)
	if navHoriz == defaultBuildContextSet.horizontal || !navHoriz.navCompact || navHoriz.toolbar != toolbarHorizontal {
		t.Fatalf("reserved field lost across withToolbar: %+v", navHoriz)
	}
	cNav1 := &buildContext{stringsVersion: 5, toolbar: toolbarHorizontal, navCompact: true}
	cNav2 := &buildContext{stringsVersion: 5, toolbar: toolbarHorizontal, navCompact: true}
	if cNav1 == cNav2 || !cNav1.equal(cNav2) {
		t.Fatal("distinct pointer equal failed with reserved fields")
	}
	if !(viewBuildInput{scope: "nav", ctx: cNav1}).equal(viewBuildInput{scope: "nav", ctx: cNav2}) {
		t.Fatal("viewBuildInput.equal failed across distinct *buildContext pointers with reserved fields")
	}
	if !(memoInput{ctx: cNav1}).equal(memoInput{ctx: cNav2}) {
		t.Fatal("memoInput.equal failed across distinct *buildContext pointers with reserved fields")
	}

	// Zero-alloc check for nil context, shared default/SetStrings toolbar snapshots, and equal paths.
	w := &windowRuntime{app: app, layoutVersion: 7}
	bDefault := &builder{w: &windowRuntime{layoutVersion: 7}, f: &frame{}}
	bCustom := &builder{w: w, f: &frame{}, ctx: snap2.root}
	parent := &node{
		nodeBuild: &nodeBuild{id: "p"},
		slot:      &nodeSlot{key: layoutKey{id: "p"}},
	}
	ts := textStyle{size: 14}
	c1 := &buildContext{stringsVersion: 5, toolbar: toolbarHorizontal, theme: DarkTheme()}
	c2 := &buildContext{stringsVersion: 5, toolbar: toolbarHorizontal, theme: DarkTheme()}
	tNegZero := float32(math.Copysign(0, -1))
	tNaN := float32(math.NaN())
	thNormA := &Theme{FontSize: tNaN, Radius: tNegZero, Text: Color{R: tNaN, G: tNegZero, A: 1}}
	thNormB := &Theme{FontSize: 0, Radius: 0, Text: Color{R: 0, G: 0, A: 1}}
	cNormA := &buildContext{theme: thNormA}
	cNormB := &buildContext{theme: thNormB}
	if !cNormA.equal(cNormB) || !cNormB.equal(cNormA) {
		t.Fatal("buildContext.equal failed normalized float NaN / -0.0 equality on theme")
	}

	if allocs := testing.AllocsPerRun(50, func() {
		if bDefault.withToolbar(toolbarNone) != nil {
			t.Fatal("expected nil")
		}
		if bDefault.withToolbar(toolbarHorizontal) != defaultBuildContextSet.horizontal {
			t.Fatal("expected shared default horizontal toolbar ctx")
		}
		if bDefault.withToolbar(toolbarVertical) != defaultBuildContextSet.vertical {
			t.Fatal("expected shared default vertical toolbar ctx")
		}
		bDefault.ctx = defaultBuildContextSet.horizontal
		if bDefault.withToolbar(toolbarVertical) != defaultBuildContextSet.vertical {
			t.Fatal("expected shared default vertical transition")
		}
		if bDefault.withToolbar(toolbarNone) != nil {
			t.Fatal("expected reset to nil")
		}
		bDefault.ctx = nil

		if got := w.buildContextSet().root; got != snap2.root {
			t.Fatal("expected cached SetStrings root snapshot")
		}
		bCustom.ctx = bCustom.withToolbar(toolbarHorizontal)
		if bCustom.ctx != snap2.horizontal {
			t.Fatal("expected shared SetStrings horizontal toolbar ctx")
		}
		bCustom.ctx = bCustom.withToolbar(toolbarVertical)
		if bCustom.ctx != snap2.vertical {
			t.Fatal("expected shared SetStrings vertical toolbar ctx")
		}
		bCustom.ctx = bCustom.withToolbar(toolbarNone)
		if bCustom.ctx != snap2.root {
			t.Fatal("expected shared SetStrings root reset")
		}

		if !bDefault.ctx.equal(nil) {
			t.Fatal("expected equal")
		}
		if !c1.equal(c2) {
			t.Fatal("expected equal values")
		}
		in := bDefault.viewInput(parent, "s", ts, false)
		if !in.equal(in) {
			t.Fatal("expected viewBuildInput.equal")
		}
		min := bDefault.memoInput(parent, ts, false)
		if !min.equal(min) {
			t.Fatal("expected memoInput.equal")
		}
	}); allocs != 0 {
		t.Fatalf("shared buildContext / equal paths allocated %v times, want 0", allocs)
	}

	// Normal headless window without Toolbar or SetStrings keeps b.ctx == nil and
	// reuses cached child views across parent re-renders.
	header := "a"
	child := newView(func(cx *Cx) Element {
		return Div().ID("box").Child(Text("static").ID("t"))
	})
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			Text(header).ID("hdr"),
			Embed(child),
			Div().ID("memo").Child(Text("memo").ID("mt")),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200})
	defer h.Close()

	h.do(func() {
		if c := h.w.views[child].build; c == nil || c.input.ctx != nil {
			t.Fatalf("default child build input ctx = %+v, want nil", c)
		}
		if m := h.w.presented.byID.get("root/memo"); m == nil || m.memo == nil || m.memo.in.ctx != nil {
			t.Fatalf("default memo input ctx = %+v, want nil", m)
		}
	})
	update(h, root, func() { header = "b" })
	h.do(func() {
		if c := h.w.views[child].build; c == nil || c.input.ctx != nil {
			t.Fatalf("post-update default child build input ctx = %+v, want nil", c)
		}
		if m := h.w.presented.byID.get("root/memo"); m == nil || m.memo == nil || m.memo.in.ctx != nil {
			t.Fatalf("post-update default memo input ctx = %+v, want nil", m)
		}
	})
}

func TestBuildContextAndInputEqualFieldGuard(t *testing.T) {
	// Verify viewInputFlags retains at least 2 spare bits after extracting toolbarContext.
	if viewFlagFitRoot >= 1<<6 {
		t.Fatalf("viewFlagFitRoot = %#x consumes spare bits of uint8 flags", viewFlagFitRoot)
	}

	// Every field of buildContext must participate in buildContext.equal and zero normalization.
	ctxType := reflect.TypeFor[buildContext]()
	for i := range ctxType.NumField() {
		f := ctxType.Field(i)
		var modified buildContext
		fv := reflect.ValueOf(&modified).Elem().Field(i)
		reflect.NewAt(f.Type, unsafe.Pointer(fv.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type))

		var zeroCtx buildContext
		if (&modified).equal(&zeroCtx) || (&zeroCtx).equal(&modified) {
			t.Errorf("buildContext.%s: equal ignored field difference", f.Name)
		}
		if (&modified).equal(nil) || (*buildContext)(nil).equal(&modified) {
			t.Errorf("buildContext.%s: equal against nil ignored field difference", f.Name)
		}
		copyVal := modified
		if !(&modified).equal(&copyVal) {
			t.Errorf("buildContext.%s: distinct pointers with identical fields reported unequal", f.Name)
		}
	}
	if !(*buildContext)(nil).equal(&buildContext{}) || !(&buildContext{}).equal(nil) {
		t.Fatal("nil *buildContext and zero-value &buildContext{} must compare equal")
	}

	// Every field of viewBuildInput must participate in viewBuildInput.equal.
	vbiType := reflect.TypeFor[viewBuildInput]()
	for i := range vbiType.NumField() {
		f := vbiType.Field(i)
		var base, changed viewBuildInput
		if f.Type == reflect.TypeFor[*buildContext]() {
			changed.ctx = &buildContext{stringsVersion: 1}
		} else {
			fv := reflect.ValueOf(&changed).Elem().Field(i)
			reflect.NewAt(f.Type, unsafe.Pointer(fv.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type))
		}
		if changed.equal(base) || base.equal(changed) {
			t.Errorf("viewBuildInput.%s: equal ignored field difference", f.Name)
		}
	}
	// Distinct *buildContext pointers with identical content (including distinct *Theme snapshots) must match.
	vbiA := viewBuildInput{scope: "a", ctx: &buildContext{stringsVersion: 2, toolbar: toolbarHorizontal, navCompact: true, theme: DarkTheme()}}
	vbiB := viewBuildInput{scope: "a", ctx: &buildContext{stringsVersion: 2, toolbar: toolbarHorizontal, navCompact: true, theme: DarkTheme()}}
	if !vbiA.equal(vbiB) || !vbiB.equal(vbiA) {
		t.Fatal("viewBuildInput.equal failed for distinct pointers with identical buildContext values")
	}

	// Every field of memoInput must participate in memoInput.equal.
	miType := reflect.TypeFor[memoInput]()
	for i := range miType.NumField() {
		f := miType.Field(i)
		var base, changed memoInput
		if f.Type == reflect.TypeFor[*buildContext]() {
			changed.ctx = &buildContext{stringsVersion: 1}
		} else {
			fv := reflect.ValueOf(&changed).Elem().Field(i)
			reflect.NewAt(f.Type, unsafe.Pointer(fv.UnsafeAddr())).Elem().Set(nonzeroValue(t, f.Type))
		}
		if changed.equal(base) || base.equal(changed) {
			t.Errorf("memoInput.%s: equal ignored field difference", f.Name)
		}
	}
	miA := memoInput{layoutVersion: 3, toolbarNoShrink: true, ctx: &buildContext{stringsVersion: 4, toolbar: toolbarVertical, controlSize: 2, theme: DarkTheme()}}
	miB := memoInput{layoutVersion: 3, toolbarNoShrink: true, ctx: &buildContext{stringsVersion: 4, toolbar: toolbarVertical, controlSize: 2, theme: DarkTheme()}}
	if !miA.equal(miB) || !miB.equal(miA) {
		t.Fatal("memoInput.equal failed for distinct pointers with identical buildContext values")
	}
}

func TestBuildContextIncrementalReuseAndPathRestore(t *testing.T) {
	t.Run("distinct_pointer_reuse_in_toolbar_and_set_strings", func(t *testing.T) {
		header := "v1"
		vertical := false
		inToolbar := true
		childRenders := 0
		memoBuilds := 0

		childView := newView(func(cx *Cx) Element {
			childRenders++
			return Div().ID("child").Row().Gap(4).Child(
				Button("cbtn", "Child"),
				Text("label").ID("clbl"),
			)
		})

		root := newView(func(cx *Cx) Element {
			memoNode := Div().ID("memo-box").Child(Text("static").ID("memo-txt"))
			wrappedMemo := Memo("toolbar-memo", func(cx *Cx) Element {
				memoBuilds++
				return Button("mbtn", "MemoBtn")
			})
			var container Element
			if inToolbar {
				tb := Toolbar("tb").Width(400)
				if vertical {
					tb.Vertical()
				}
				container = tb.Child(
					ToolbarItem(Text("nonbtn").ID("nonbtn")).Pin(),
					ToolbarItem(Embed(childView)).Pin(),
					ToolbarItem(memoNode).Pin(),
					ToolbarItem(wrappedMemo).Pin(),
				)
			} else {
				container = Div().ID("plain").Column().Child(
					Text("nonbtn").ID("nonbtn"),
					Embed(childView),
					memoNode,
					wrappedMemo,
				)
			}
			return Div().ID("root").Column().SizeFull().Child(
				Text(header).ID("hdr"),
				container,
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 320})
		defer h.Close()
		noErrors(t, h)

		initialMemoBuilds := memoBuilds
		var verifyInc, verifyNotify bool
		var firstCtx *buildContext
		var firstChildNode, firstMemoNode, firstMemoBtnNode *node
		var reusedViews0, reusedElems0 int
		h.do(func() {
			verifyInc = h.w.verifyIncremental
			verifyNotify = h.w.verifyNotify
			firstCtx = h.w.views[childView].build.input.ctx
			firstChildNode = h.w.presented.byID.get("root/tb/child")
			firstMemoNode = h.w.presented.byID.get("root/tb/memo-box")
			firstMemoBtnNode = h.w.presented.byID.get("root/tb/mbtn")
			reusedViews0 = h.w.reusedViews
			reusedElems0 = h.w.reusedElems
		})
		if (!verifyNotify && childRenders != 1) || childRenders == 0 || memoBuilds == 0 {
			t.Fatalf("initial renders=(%d, %d), want (1, >0) (verifyNotify=%v)", childRenders, memoBuilds, verifyNotify)
		}
		if firstCtx == nil || firstCtx.toolbar != toolbarHorizontal {
			t.Fatalf("initial child ctx = %+v, want horizontal toolbar", firstCtx)
		}
		// Non-button inside ToolbarItem receives Shrink(0) via toolbarNoShrink flag.
		if nonBtn := presentedNode(h, "root/tb/nonbtn"); nonBtn == nil || nonBtn.style.set[0]&sShrink == 0 || nonBtn.style.shrink != 0 {
			t.Fatalf("ToolbarItem non-button did not receive Shrink(0): %+v", nonBtn)
		}

		// Re-render parent: Toolbar builds anew and reuses the shared *buildContext
		// snapshot pointer; childView and memo-box must stay 100% reused.
		update(h, root, func() { header = "v2" })
		noErrors(t, h)
		// Under AMBI_VERIFY_INCREMENTAL=1, skipSlot still executes Memo's closure via verifySkipOutput;
		// under AMBI_VERIFY_NOTIFY=1, twinComponent re-executes Memo.Build on reused components.
		// Check exact closure-skip counts only when neither verifier is active while asserting
		// shared snapshot pointer stability, node pointer reuse, and reuse counters in all modes.
		if (!verifyNotify && childRenders != 1) || (!verifyInc && !verifyNotify && memoBuilds != initialMemoBuilds) {
			t.Fatalf("after unrelated parent update renders=(%d, %d), want (1, %d) (verifyInc=%v verifyNotify=%v)",
				childRenders, memoBuilds, initialMemoBuilds, verifyInc, verifyNotify)
		}
		h.do(func() {
			if gotCtx := h.w.views[childView].build.input.ctx; gotCtx != firstCtx {
				t.Fatalf("shared default toolbar ctx changed across rebuilds: %p != %p", gotCtx, firstCtx)
			}
			if h.w.reusedViews <= reusedViews0 {
				t.Fatalf("childView was not reused across rebuilds: reusedViews %d -> %d", reusedViews0, h.w.reusedViews)
			}
			if h.w.reusedElems <= reusedElems0 {
				t.Fatalf("memo-box was not reused across distinct *buildContext pointers: reusedElems %d -> %d", reusedElems0, h.w.reusedElems)
			}
			if got := h.w.presented.byID.get("root/tb/child"); got != firstChildNode {
				t.Fatalf("child node pointer changed despite identical buildContext")
			}
			if got := h.w.presented.byID.get("root/tb/memo-box"); got != firstMemoNode {
				t.Fatalf("memo node pointer changed despite identical buildContext")
			}
			if got := h.w.presented.byID.get("root/tb/mbtn"); got != firstMemoBtnNode {
				t.Fatalf("memo child button node pointer changed despite identical buildContext")
			}
			reusedViews0 = h.w.reusedViews
			reusedElems0 = h.w.reusedElems
		})

		// SetStrings activates non-zero stringsVersion on buildContext. Subsequent unrelated
		// parent renders allocate new *buildContext pointers every pass and must still reuse.
		custom := testCustomStrings()
		h.Run(func(a *App) { a.SetStrings(custom) })
		noErrors(t, h)
		rendersAfterStrings := childRenders
		memoBuildsAfterStrings := memoBuilds
		var ctxAfterStrings *buildContext
		var childNodeAfterStrings, memoNodeAfterStrings, memoBtnAfterStrings *node
		h.do(func() {
			ctxAfterStrings = h.w.views[childView].build.input.ctx
			childNodeAfterStrings = h.w.presented.byID.get("root/tb/child")
			memoNodeAfterStrings = h.w.presented.byID.get("root/tb/memo-box")
			memoBtnAfterStrings = h.w.presented.byID.get("root/tb/mbtn")
			reusedViews0 = h.w.reusedViews
			reusedElems0 = h.w.reusedElems
		})
		if ctxAfterStrings == nil || ctxAfterStrings.stringsVersion != 1 || ctxAfterStrings.toolbar != toolbarHorizontal {
			t.Fatalf("post-SetStrings ctx = %+v, want stringsVersion=1 toolbar=horizontal", ctxAfterStrings)
		}

		update(h, root, func() { header = "v3" })
		noErrors(t, h)
		if (!verifyNotify && childRenders != rendersAfterStrings) || (!verifyInc && !verifyNotify && memoBuilds != memoBuildsAfterStrings) {
			t.Fatalf("post-SetStrings unrelated update renders=(%d, %d), want (%d, %d) (verifyInc=%v verifyNotify=%v)",
				childRenders, memoBuilds, rendersAfterStrings, memoBuildsAfterStrings, verifyInc, verifyNotify)
		}
		h.do(func() {
			if gotCtx := h.w.views[childView].build.input.ctx; gotCtx != ctxAfterStrings {
				t.Fatalf("post-SetStrings toolbar ctx changed across unrelated update: %p != %p", gotCtx, ctxAfterStrings)
			}
			if h.w.reusedViews <= reusedViews0 || h.w.reusedElems <= reusedElems0 {
				t.Fatalf("reuse failed after SetStrings: views %d->%d elems %d->%d",
					reusedViews0, h.w.reusedViews, reusedElems0, h.w.reusedElems)
			}
			if h.w.presented.byID.get("root/tb/child") != childNodeAfterStrings ||
				h.w.presented.byID.get("root/tb/memo-box") != memoNodeAfterStrings ||
				h.w.presented.byID.get("root/tb/mbtn") != memoBtnAfterStrings {
				t.Fatal("nodes rebuilt despite identical stringsVersion+toolbar buildContext")
			}
		})

		// Changing toolbar orientation invalidates childView and updates Memo's lowered button.
		var btnColorBefore Color
		h.do(func() { btnColorBefore = h.w.presented.byID.get("root/tb/mbtn").style.bg })
		update(h, root, func() { vertical = true })
		noErrors(t, h)
		h.do(func() {
			if ctx := h.w.views[childView].build.input.ctx; ctx == nil || ctx.toolbar != toolbarVertical {
				t.Fatalf("vertical toolbar ctx = %+v, want toolbarVertical", ctx)
			}
			if m := h.w.presented.byID.get("root/tb/memo-box"); m == nil || m.memo == nil || m.memo.in.ctx == nil || m.memo.in.ctx.toolbar != toolbarVertical {
				t.Fatalf("memo ctx after vertical switch = %+v", m)
			}
		})

		// Leaving Toolbar altogether reverts toolbar context to toolbarNone while keeping stringsVersion.
		update(h, root, func() { inToolbar = false })
		noErrors(t, h)
		h.do(func() {
			if ctx := h.w.views[childView].build.input.ctx; ctx == nil || ctx.toolbar != toolbarNone || ctx.stringsVersion != 1 {
				t.Fatalf("outside-toolbar ctx = %+v, want toolbarNone + stringsVersion=1", ctx)
			}
			if btn := h.w.presented.byID.get("root/plain/mbtn"); btn == nil || btn.style.bg == btnColorBefore {
				t.Fatalf("button inside Memo did not rebuild non-toolbar background: %v vs %v", btn, btnColorBefore)
			}
		})
	})

	t.Run("layer_resets_toolbar_and_preserves_strings_version", func(t *testing.T) {
		root := newView(func(cx *Cx) Element {
			return Div().ID("root").SizeFull().Child(
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).Width(400).Child(
					Button("tb-btn", "TB"),
					Div().ID("anchor").Child(
						Button("trig", "Open"),
						Popover("pop").Content(
							Div().ID("pop-body").Column().Child(
								Button("pop-btn", "PopButton"),
								SearchField("pop-sf", "x").OnChange(func(*Cx, string) {}),
							),
						),
					),
				),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 320, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		custom := testCustomStrings()
		h.Run(func(a *App) { a.SetStrings(custom) })
		noErrors(t, h)

		if clr := h.Find("root/tb/anchor/pop/pop-body/pop-sf/clear"); clr == nil || clr.Label != custom.ClearSearch {
			t.Fatalf("popover SearchField clear label = %+v, want %q", clr, custom.ClearSearch)
		}
		h.do(func() {
			tbBtn := h.w.presented.byID.get("root/tb/tb-btn")
			popBtn := h.w.presented.byID.get("root/tb/anchor/pop/pop-body/pop-btn")
			if tbBtn == nil || popBtn == nil {
				t.Fatalf("missing toolbar or popover button: tb=%v pop=%v", tbBtn, popBtn)
			}
			// Toolbar button uses flat transparent background while popover button keeps standard button background.
			if tbBtn.style.bg == popBtn.style.bg {
				t.Fatalf("popover button inherited toolbar button styling (bg=%+v)", popBtn.style.bg)
			}
		})
	})

	t.Run("path_rebuild_and_foreach_preserve_and_restore_context", func(t *testing.T) {
		leafText := "leaf-1"
		leafView := newView(func(cx *Cx) Element {
			return Div().ID("leaf").Child(
				Button("leaf-btn", leafText),
			)
		})
		midView := newView(func(cx *Cx) Element {
			return Div().ID("mid").Column().Child(
				Embed(leafView),
			)
		})

		type rowItem struct {
			key  string
			text string
		}
		rows := NewModel(func(r rowItem) string { return r.key },
			rowItem{key: "a", text: "Alpha"},
			rowItem{key: "b", text: "Beta"},
		)

		feView := newView(func(cx *Cx) Element {
			return Div().ID("fe-wrap").Row().Child(
				ForEach(rows, func(cx *Cx, r rowItem) Element {
					return Div().ID("row").Child(Button("rbtn", r.text))
				}),
			)
		})

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).Width(500).Child(
					Embed(midView),
					Embed(feView),
				),
				Button("outside-btn", "Outside"),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 560, Height: 360, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var leafCtx0 *buildContext
		var outBtnBG Color
		h.do(func() {
			leafCtx0 = h.w.views[leafView].build.input.ctx
			outBtnBG = h.w.presented.byID.get("root/outside-btn").style.bg
		})
		if leafCtx0 == nil || leafCtx0.toolbar != toolbarHorizontal {
			t.Fatalf("initial leafView ctx = %+v, want toolbarHorizontal", leafCtx0)
		}

		// Trigger a path rebuild on leafView alone while midView and root reuse along paths.
		var pathViews0 int
		h.do(func() { pathViews0 = h.w.pathViews })
		update(h, leafView, func() { leafText = "leaf-2" })
		noErrors(t, h)
		h.do(func() {
			if h.w.pathViews <= pathViews0 {
				t.Fatalf("expected path rebuild on leafView update, pathViews %d -> %d", pathViews0, h.w.pathViews)
			}
			if ctx := h.w.views[leafView].build.input.ctx; ctx == nil || ctx.toolbar != toolbarHorizontal {
				t.Fatalf("post-path-rebuild leafView ctx = %+v, want toolbarHorizontal", ctx)
			}
			// Sibling button outside Toolbar must not be polluted by path rebuild context.
			if got := h.w.presented.byID.get("root/outside-btn").style.bg; got != outBtnBG {
				t.Fatalf("outside button background changed after path rebuild: %+v vs %+v", got, outBtnBG)
			}
		})

		// Update one ForEach row inside an Embed inside Toolbar (so feView's path
		// stops at fe-wrap without crossing RoleToolbar, hitting forEachPathStep),
		// verify the target row shows Beta-2, the unchanged row retains node identity,
		// and context is preserved for the rebuilt row and restored on outside-btn.
		var pathViewsBeforeFE int
		var rowANode0, rowABtn0 *node
		h.do(func() {
			pathViewsBeforeFE = h.w.pathViews
			rowANode0 = h.w.presented.byID.get("root/tb/fe-wrap/a/row")
			rowABtn0 = h.w.presented.byID.get("root/tb/fe-wrap/a/row/rbtn")
		})
		if rowANode0 == nil || rowABtn0 == nil {
			t.Fatalf("missing initial row A nodes: row=%v btn=%v", rowANode0, rowABtn0)
		}
		h.Run(func(*App) {
			rows.Set(1, rowItem{key: "b", text: "Beta-2"})
		})
		noErrors(t, h)
		h.do(func() {
			if h.w.pathViews <= pathViewsBeforeFE {
				t.Fatalf("expected ForEach path rebuild inside feView, pathViews %d -> %d", pathViewsBeforeFE, h.w.pathViews)
			}
			if got := h.w.presented.byID.get("root/tb/fe-wrap/a/row"); got != rowANode0 {
				t.Fatalf("unchanged ForEach row A rebuilt: %p != %p", got, rowANode0)
			}
			if got := h.w.presented.byID.get("root/tb/fe-wrap/a/row/rbtn"); got != rowABtn0 {
				t.Fatalf("unchanged ForEach row A button rebuilt: %p != %p", got, rowABtn0)
			}
			rbtn := h.w.presented.byID.get("root/tb/fe-wrap/b/row/rbtn")
			outBtn := h.w.presented.byID.get("root/outside-btn")
			if rbtn == nil || outBtn == nil {
				t.Fatalf("missing ForEach row button (%v) or outside button (%v)", rbtn, outBtn)
			}
			if rbtn.label != "Beta-2" || len(rbtn.children) == 0 || rbtn.children[0].text != "Beta-2" {
				t.Fatalf("updated ForEach row text = label:%q children:%+v, want Beta-2", rbtn.label, rbtn.children)
			}
			if rbtn.style.bg == outBtn.style.bg {
				t.Fatalf("ForEach row button inside Toolbar lost toolbar context or polluted outside button")
			}
			if outBtn.style.bg != outBtnBG {
				t.Fatalf("outside button background changed after ForEach path rebuild: %+v vs %+v", outBtn.style.bg, outBtnBG)
			}
		})
	})

	t.Run("foreach_path_step_restores_caller_context", func(t *testing.T) {
		type rowItem struct {
			key  string
			text string
		}
		liveRows := NewModel(func(r rowItem) string { return r.key },
			rowItem{key: "a", text: "Alpha"},
			rowItem{key: "b", text: "Beta"},
		)
		var liveRowCtx *buildContext
		liveFEView := newView(func(cx *Cx) Element {
			return Div().ID("fe-wrap").Row().Child(
				ForEach(liveRows, func(cx *Cx, r rowItem) Element {
					if cx.w != nil && cx.w.activeBuilder != nil {
						liveRowCtx = cx.w.activeBuilder.ctx
					}
					return Div().ID("row").Child(Button("rbtn", r.text))
				}),
			)
		})
		liveRoot := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Child(
				Toolbar("tb").OverflowMode(ToolbarOverflowNone).Width(500).Child(
					Embed(liveFEView),
				),
				Button("outside-btn", "Outside"),
			)
		})

		h := NewHeadless(liveRoot, HeadlessOptions{Width: 560, Height: 360, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Run the manual forEachPathStep probe inside an isolated synchronous windowRuntime
		// with its own FontSystem, App, Model, and Views so uncommitted probe state or font
		// cache generations cannot touch h's subsequent verified incremental frames.
		probeFonts, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatalf("NewFontSystem: %v", err)
		}
		t.Cleanup(probeFonts.Close)

		callerCtx := &buildContext{stringsVersion: 77, toolbar: toolbarNone}
		var feCachedCtx, duringRowCtx, afterCtx *buildContext
		var duringRowNoShrink, afterNoShrink, duringMismatch, probeNotify, okStep, stepFailed bool
		var duringCalls int
		var probeErr error
		var stepErrs []error
		var rbtnAfter *node
		var outBtnBG Color

		h.do(func() {
			outBtnBG = h.w.presented.byID.get("root/outside-btn").style.bg

			probeRows := NewModel(func(r rowItem) string { return r.key },
				rowItem{key: "a", text: "Alpha"},
				rowItem{key: "b", text: "Beta"},
			)
			checkRowBuild := false
			probeFEView := newView(func(cx *Cx) Element {
				return Div().ID("fe-wrap").Row().Child(
					ForEach(probeRows, func(cx *Cx, r rowItem) Element {
						if checkRowBuild && cx.w != nil && cx.w.activeBuilder != nil {
							duringCalls++
							duringRowCtx = cx.w.activeBuilder.ctx
							duringRowNoShrink = cx.w.activeBuilder.toolbarNoShrink
							if duringRowCtx != feCachedCtx || duringRowNoShrink {
								duringMismatch = true
							}
						}
						return Div().ID("row").Child(Button("rbtn", r.text))
					}),
				)
			})
			probeRoot := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().SizeFull().Child(
					Toolbar("tb").OverflowMode(ToolbarOverflowNone).Width(500).Child(
						Embed(probeFEView),
					),
				)
			})

			probeApp := newApp(nil, probeFonts)
			probeApp.name = "probe"
			probeApp.setupDone = true
			probeApp.instantHeadless = true
			probeApp.locale = headlessLocale.clone()
			probeApp.autoDirection = h.app.autoDirection
			probeApp.onError = func(err error) {
				if probeErr == nil {
					probeErr = err
				}
			}
			probeW := probeApp.openHeadless(WindowOptions{Width: 560, Height: 360}, probeRoot)
			probeW.verifyIncremental = true
			probeNotify = probeW.verifyNotify
			defer probeW.cancel()

			probeW.produceFrame(true)
			if probeErr != nil {
				return
			}

			c := probeW.views[probeFEView].build
			if c == nil || len(c.views) != 1 {
				t.Fatalf("feView build cache = %+v, want 1 inner forEach build", c)
			}
			d := c.views[0]
			fe, ok := d.component.(*forEachSlot)
			if !ok {
				t.Fatalf("feView inner component = %T, want *forEachSlot", d.component)
			}
			feCachedCtx = d.input.ctx
			if feCachedCtx.equal(callerCtx) {
				t.Fatalf("callerCtx %+v must differ from cached ForEach ctx %+v", callerCtx, feCachedCtx)
			}

			// Mutate row b on the isolated model and invoke forEachPathStep directly with callerCtx.
			probeRows.Set(1, rowItem{key: "b", text: "Beta-2"})
			probeW.passSeq++
			probeW.building = true
			probeW.prepareLayout()
			ids := make(map[string]*node)
			b := &builder{
				w:       probeW,
				tree:    probeW.tree,
				th:      probeApp.theme,
				strings: probeApp.resolvedStrings(),
				fonts:   probeApp.fonts,
				scale:   probeW.scale,
				f: &frame{
					byID:   nodeIndex{base: ids},
					width:  probeW.width,
					height: probeW.height,
					scale:  probeW.scale,
					pass:   probeW.passSeq,
					work:   true,
				},
				ids:             ids,
				nodes:           newNodeArena(probeW.frameNodes),
				ctx:             callerCtx,
				toolbarNoShrink: true,
			}
			probeW.activeBuilder = b
			defer func() {
				probeW.activeBuilder = nil
				probeW.building = false
			}()

			clear(c.inner)
			c.inner = c.inner[:0]
			checkRowBuild = true
			resRoot, ok := b.forEachPathStep(c, fe, d, c.root, c.root)
			checkRowBuild = false
			okStep = ok
			stepFailed = b.failed()
			if len(b.errs) > 0 {
				stepErrs = append([]error(nil), b.errs...)
			}
			afterCtx = b.ctx
			afterNoShrink = b.toolbarNoShrink
			if resRoot != nil {
				for _, ch := range resRoot.children {
					if ch.id == "root/tb/fe-wrap/b/row" && len(ch.children) > 0 {
						rbtnAfter = ch.children[0]
					}
				}
			}
		})

		noErrors(t, h)
		if probeErr != nil {
			t.Fatalf("isolated probe window reported error: %v", probeErr)
		}
		if !okStep || stepFailed || len(stepErrs) != 0 {
			t.Fatalf("forEachPathStep failed: ok=%v failed=%v errs=%v", okStep, stepFailed, stepErrs)
		}
		if duringCalls == 0 || duringMismatch || (!probeNotify && duringCalls != 1) {
			t.Fatalf("during ForEach row build got calls=%d mismatch=%v (ctx=%+v, noShrink=%v, notify=%v), want cached=(%+v, false) not callerCtx %+v",
				duringCalls, duringMismatch, duringRowCtx, duringRowNoShrink, probeNotify, feCachedCtx, callerCtx)
		}
		if afterCtx != callerCtx || !afterNoShrink {
			t.Fatalf("after forEachPathStep got (ctx=%+v, noShrink=%v), want restored caller (ctx=%+v, true)",
				afterCtx, afterNoShrink, callerCtx)
		}
		if rbtnAfter == nil || rbtnAfter.label != "Beta-2" || rbtnAfter.style.bg == outBtnBG {
			t.Fatalf("rebuilt row button = %+v (outsideBG=%+v), want Beta-2 with toolbar styling", rbtnAfter, outBtnBG)
		}

		// Verify h's live verified incremental pipeline stays unpolluted for subsequent updates.
		liveRowCtx = nil
		h.Run(func(*App) {
			liveRows.Set(1, rowItem{key: "b", text: "Beta-live"})
		})
		noErrors(t, h)
		h.do(func() {
			rbtn := h.w.presented.byID.get("root/tb/fe-wrap/b/row/rbtn")
			if rbtn == nil || rbtn.label != "Beta-live" {
				t.Fatalf("live window subsequent row update = %+v, want Beta-live", rbtn)
			}
			if liveRowCtx != defaultBuildContextSet.horizontal {
				t.Fatalf("live window row ctx = %+v, want shared horizontal context", liveRowCtx)
			}
		})
		noErrors(t, h)
	})
}
