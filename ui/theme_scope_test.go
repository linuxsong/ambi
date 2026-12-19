package ui

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type testThemeComponent struct {
	ComponentBase
	id     string
	builds *int
	lastTh **Theme
	label  string
}

func (c *testThemeComponent) Build(cx *Cx) Element {
	if !cx.w.rechecking && !cx.w.verifying() {
		*c.builds++
	}
	th := cx.Theme()
	if c.lastTh != nil {
		*c.lastTh = th
	}
	return Div().ID(c.id).Background(th.Surface).Child(Text(c.label).ID("lbl"))
}

var (
	testObsThemeCounts [8]int
	testObsLastThemes  [8]*Theme
)

func resetTestObsThemeState() {
	clear(testObsThemeCounts[:])
	clear(testObsLastThemes[:])
}

type testObservedThemeComp struct {
	ComponentBase
	Observed
	id      string
	slotIdx int
}

func (c *testObservedThemeComp) Build(cx *Cx) Element {
	if !cx.w.rechecking && !cx.w.verifying() {
		testObsThemeCounts[c.slotIdx]++
	}
	th := cx.Theme()
	testObsLastThemes[c.slotIdx] = th
	return Div().ID(c.id).Background(th.Surface).Child(Text("obs").ID("txt"))
}

type testObservedBarrierComp struct {
	ComponentBase
	Observed
	id       string
	slotIdx  int
	memoSlot int
}

func (c *testObservedBarrierComp) Build(cx *Cx) Element {
	if !cx.w.rechecking && !cx.w.verifying() {
		testObsThemeCounts[c.slotIdx]++
	}
	return WithTheme(DarkTheme(), func(innerCx *Cx) Element {
		return Memo("inner-memo", func(mCx *Cx) Element {
			if !mCx.w.rechecking && !mCx.w.verifying() {
				testObsThemeCounts[c.memoSlot]++
			}
			return Text(fmt.Sprintf("%02x", uint8(mCx.Theme().Accent.R*255))).ID("mtxt")
		})
	})
}

func TestWithThemeSnapshotReuseAndInPlaceMutation(t *testing.T) {
	resetTestObsThemeState()
	// 1. Repeatedly passing newly constructed DarkTheme() in steady state reuses
	//    the exact snapshot pointer with zero false invalidations and zero *Theme allocs.
	var lastLocalTh *Theme
	var outerRenders, memoBuilds, viewRenders int

	comp := &testObservedThemeComp{id: "comp", slotIdx: 0}
	childView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			viewRenders++
		}
		_ = cx.Theme()
		return Div().ID("cv").Child(Text("child"))
	})

	tick := 0
	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			outerRenders++
		}
		return Div().ID("root").Column().Child(
			Text(fmt.Sprintf("tick:%d", tick)).ID("hdr"),
			WithTheme(DarkTheme(), func(innerCx *Cx) Element {
				lastLocalTh = innerCx.Theme()
				return Div().ID("card").Column().Child(
					comp,
					Embed(childView),
					Memo("memo", func(mCx *Cx) Element {
						if !mCx.w.rechecking && !mCx.w.verifying() {
							memoBuilds++
						}
						return Div().ID("mbox").Background(mCx.Theme().Accent)
					}),
				)
			}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	firstSnap := lastLocalTh
	if firstSnap == nil {
		t.Fatal("initial scoped Theme() returned nil")
	}
	if testObsLastThemes[0] != firstSnap {
		t.Fatalf("component saw theme %p, want %p", testObsLastThemes[0], firstSnap)
	}

	viewRendersAfterFirst := viewRenders
	memoBuildsAfterFirst := memoBuilds
	compBuildsAfterFirst := testObsThemeCounts[0]

	for i := 1; i <= 4; i++ {
		update(h, root, func() { tick = i })
		noErrors(t, h)
		if lastLocalTh != firstSnap {
			t.Fatalf("step %d: DarkTheme() snapshot pointer changed %p -> %p (want reuse)", i, firstSnap, lastLocalTh)
		}
		if viewRenders != viewRendersAfterFirst {
			t.Fatalf("step %d: child View falsely re-rendered (%d -> %d)", i, viewRendersAfterFirst, viewRenders)
		}
		if memoBuilds != memoBuildsAfterFirst {
			t.Fatalf("step %d: Memo falsely rebuilt (%d -> %d)", i, memoBuildsAfterFirst, memoBuilds)
		}
		if testObsThemeCounts[0] != compBuildsAfterFirst {
			t.Fatalf("step %d: Component falsely rebuilt (%d -> %d)", i, compBuildsAfterFirst, testObsThemeCounts[0])
		}
	}

	// Steady-state resolveScopedTheme / resolveRootTheme must perform zero heap allocations
	// on a real nil-pool candidate builder and retain custom scoped snapshots across keepView frames.
	customBrand := *DarkTheme()
	customBrand.Accent = RGB(0x11aa88)
	var customLast *Theme
	var customSnapFirst *Theme

	h.do(func() {
		cand := &frame{rootTheme: h.w.presented.rootTheme, work: true}
		b := &builder{w: h.w, f: cand}
		freshDark := *DarkTheme()
		freshLight := *LightTheme()
		if allocs := testing.AllocsPerRun(50, func() {
			b.themePool = nil
			b.presentedThemeMask = 0
			if got := b.resolveScopedTheme(&freshDark); got != firstSnap {
				t.Fatalf("resolveScopedTheme(DarkTheme) returned %p, want %p", got, firstSnap)
			}
			if b.themePool != nil {
				t.Fatalf("steady-state resolveScopedTheme allocated candidate themePool slice")
			}
			if got := b.resolveRootTheme(&freshLight); got != &lightThemeSnap {
				t.Fatalf("resolveRootTheme(LightTheme) returned %p, want %p", got, &lightThemeSnap)
			}
			if got := b.resolveRootTheme(&freshDark); got != &darkThemeSnap {
				t.Fatalf("resolveRootTheme(DarkTheme) returned %p, want %p", got, &darkThemeSnap)
			}
		}); allocs != 0 {
			t.Fatalf("steady-state real candidate theme resolution allocated %v times, want 0", allocs)
		}
	})

	// Verify custom theme snapshot persists across kept frames (keepView) without re-allocation.
	customKeptTick := 0
	customInnerView := newView(func(cx *Cx) Element {
		customCopy := customBrand
		return WithTheme(&customCopy, func(sc *Cx) Element {
			customLast = sc.Theme()
			return Div().ID("ck-box").Background(sc.Theme().Accent).Child(Text("ck"))
		})
	})
	customHostView := newView(func(cx *Cx) Element {
		return Div().ID("ch").Column().Child(
			Embed(customInnerView),
			Div().ID("sibling").Child(Text(fmt.Sprintf("t=%d", customKeptTick))),
		)
	})
	hc := NewHeadless(customHostView, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer hc.Close()
	noErrors(t, hc)
	customSnapFirst = customLast
	if customSnapFirst == nil || customSnapFirst == firstSnap {
		t.Fatalf("expected dedicated custom theme snapshot, got %p", customSnapFirst)
	}
	// Sibling updates twice while customInnerView is kept via keepView: presented.themePool must keep customSnapFirst.
	for i := 1; i <= 2; i++ {
		update(hc, customHostView, func() { customKeptTick = i })
		noErrors(t, hc)
	}
	hc.do(func() {
		cand := &frame{rootTheme: hc.w.presented.rootTheme, work: true}
		b := &builder{w: hc.w, f: cand}
		freshCustom := customBrand
		if allocs := testing.AllocsPerRun(50, func() {
			b.themePool = nil
			b.presentedThemeMask = 0
			if got := b.resolveScopedTheme(&freshCustom); got != customSnapFirst {
				t.Fatalf("custom snapshot lost across keepView: got %p, want %p", got, customSnapFirst)
			}
		}); allocs != 0 {
			t.Fatalf("custom snapshot reuse after keepView allocated %v times, want 0", allocs)
		}
	})
	hc.Close()

	// 2. Mutating caller's *Theme pointer in place leaves historical frames / caches
	//    untouched and precisely invalidates the scope on next evaluation.
	sharedPtr := DarkTheme()
	wantOrigAccent := sharedPtr.Accent
	var observedPtr *Theme
	var histFrame *frame
	var mutViewRenders, mutCompBuilds int
	var mutCompTh *Theme

	mutChildComp := &testThemeComponent{id: "mcomp", builds: &mutCompBuilds, lastTh: &mutCompTh, label: "mut"}
	mutChildView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			mutViewRenders++
		}
		_ = cx.Theme()
		return Div().ID("mcv").Child(Text("c"))
	})
	mutRoot := newView(func(cx *Cx) Element {
		return Div().ID("mroot").Child(
			WithTheme(sharedPtr, func(scx *Cx) Element {
				observedPtr = scx.Theme()
				return Div().ID("wrap").Child(mutChildComp, Embed(mutChildView))
			}),
		)
	})
	h2 := NewHeadless(mutRoot, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: true})
	defer h2.Close()
	noErrors(t, h2)

	h2.do(func() { histFrame = h2.w.presented })
	firstMutSnap := observedPtr
	if histFrame.effectiveTheme(presentedNode(h2, "mroot/wrap"), histFrame.rootTheme).Accent != wantOrigAccent {
		t.Fatal("historical frame theme mismatch before mutation")
	}

	// Mutate caller's *Theme BEFORE invalidation: historical presented frame must stay immune.
	newAccent := RGB(0xee3355)
	sharedPtr.Accent = newAccent
	if firstMutSnap.Accent != wantOrigAccent {
		t.Fatalf("mutating caller *Theme corrupted private snapshot: %+v != %+v", firstMutSnap.Accent, wantOrigAccent)
	}
	if histFrame.effectiveTheme(presentedNode(h2, "mroot/wrap"), histFrame.rootTheme).Accent != wantOrigAccent {
		t.Fatal("mutating caller *Theme corrupted presented historical frame")
	}

	// Trigger re-evaluation using the exact same pointer sharedPtr: must allocate new snapshot and invalidate dependents.
	prevViewRenders, prevCompBuilds := mutViewRenders, mutCompBuilds
	h2.do(func() { h2.w.invalidate(mutRoot) })
	noErrors(t, h2)
	if observedPtr == firstMutSnap {
		t.Fatal("re-evaluation with mutated *Theme reused stale snapshot pointer")
	}
	if observedPtr.Accent != newAccent {
		t.Fatalf("new snapshot Accent = %+v, want %+v", observedPtr.Accent, newAccent)
	}
	if mutCompBuilds == prevCompBuilds || mutViewRenders == prevViewRenders {
		t.Fatalf("in-place mutation did not invalidate dependent Component/View: comp=%d->%d view=%d->%d",
			prevCompBuilds, mutCompBuilds, prevViewRenders, mutViewRenders)
	}
	if mutCompTh != observedPtr {
		t.Fatalf("component did not receive new snapshot after mutation")
	}
	if histFrame.effectiveTheme(histFrame.byID.get("mroot/wrap"), histFrame.rootTheme).Accent != wantOrigAccent {
		t.Fatal("historical frame changed after later re-evaluation")
	}
}

func TestWithThemeNestingNilAndZeroOrSingleRoot(t *testing.T) {
	brand := *LightTheme()
	brand.Accent = RGB(0x228833)
	brand.Text = RGB(0x115522)

	dark := *DarkTheme()

	var nilTh, outerDarkTh, innerBrandTh, afterInnerTh, backToRootTh *Theme
	showZeroRoot := false
	useNilZeroRoot := false

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			WithTheme(nil, func(c *Cx) Element {
				nilTh = c.Theme()
				return Div().ID("nil-wrap").Child(Text("at-root").ID("t-root"))
			}),
			WithTheme(&dark, func(c1 *Cx) Element {
				outerDarkTh = c1.Theme()
				// Nest WithTheme(nil) inside dark -> must stay dark
				return WithTheme(nil, func(cNil *Cx) Element {
					return Div().ID("dark-box").Column().Child(
						WithTheme(&brand, func(c2 *Cx) Element {
							innerBrandTh = c2.Theme()
							return Div().ID("brand-box").Child(Text("brand").ID("t-brand"))
						}),
						WithTheme(nil, func(c3 *Cx) Element {
							afterInnerTh = c3.Theme()
							return Text("dark-after").ID("t-dark-after")
						}),
						WithTheme(&dark, func(cZero *Cx) Element {
							if useNilZeroRoot {
								return nil
							}
							if showZeroRoot {
								return Dialog("dlg").Title("Scoped Dialog").Message("zero-root")
							}
							return nil
						}),
					)
				})
			}),
			WithTheme(nil, func(c4 *Cx) Element {
				backToRootTh = c4.Theme()
				return Text("root-end").ID("t-end")
			}),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 360, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if nilTh.Background != LightTheme().Background {
		t.Fatalf("WithTheme(nil) at root Bg = %+v, want LightTheme", nilTh.Background)
	}
	if outerDarkTh.Background != dark.Background {
		t.Fatalf("outer dark Bg = %+v, want DarkTheme", outerDarkTh.Background)
	}
	if innerBrandTh.Accent != brand.Accent {
		t.Fatalf("inner brand Accent = %+v, want %+v", innerBrandTh.Accent, brand.Accent)
	}
	if afterInnerTh != outerDarkTh {
		t.Fatalf("WithTheme(nil) inside dark did not keep dark snapshot (%p != %p)", afterInnerTh, outerDarkTh)
	}
	if backToRootTh != nilTh {
		t.Fatalf("after exiting dark, theme did not restore to root (%p != %p)", backToRootTh, nilTh)
	}

	// Zero-root WithTheme queuing Dialog then returning nil: Dialog opens with dark surface.
	update(h, v, func() { showZeroRoot = true })
	noErrors(t, h)
	dlg := presentedNode(h, "root/dark-box/dlg")
	if dlg == nil {
		t.Fatal("zero-root WithTheme Dialog was not mounted")
	}
	h.do(func() {
		gotTh := h.w.presented.effectiveTheme(dlg, h.w.presented.rootTheme)
		if gotTh.Background != dark.Background {
			t.Fatalf("zero-root Dialog effective theme Bg = %+v, want dark %+v", gotTh.Background, dark.Background)
		}
	})

	// Zero-root returning pure nil
	update(h, v, func() { showZeroRoot = false; useNilZeroRoot = true })
	noErrors(t, h)

	// Same root node wrapped in nested outer + inner WithTheme: innermost wins on themeScopes & textColorLayers.
	t.Run("nested_same_root_innermost_wins", func(t *testing.T) {
		sv := newView(func(*Cx) Element {
			return WithTheme(DarkTheme(), func(*Cx) Element {
				return WithTheme(&brand, func(*Cx) Element {
					return Div().ID("single").Child(Text("hello").ID("txt"))
				})
			})
		})
		hs := NewHeadless(sv, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer hs.Close()
		noErrors(t, hs)
		n := presentedNode(hs, "single")
		txt := presentedNode(hs, "single/txt")
		hs.do(func() {
			if got := hs.w.presented.themeScopes[n.nodeBuild]; got == nil || got.Accent != brand.Accent {
				t.Fatalf("themeScopes on nested single root = %+v, want innermost brand", got)
			}
			if txt.ts.color != brand.Text {
				t.Fatalf("nested single root child text color = %+v, want brand.Text %+v", txt.ts.color, brand.Text)
			}
		})
	})

	// Error paths: returning ForEach directly or nil build callback must report build errors cleanly.
	t.Run("reject_direct_foreach_and_nil_build", func(t *testing.T) {
		m := NewModel(func(s string) string { return s }, "a", "b")
		badFE := newView(func(*Cx) Element {
			return Div().ID("box").Child(
				WithTheme(DarkTheme(), func(*Cx) Element {
					return ForEach(m, func(_ *Cx, item string) Element { return Text(item) })
				}),
			)
		})
		hfe := NewHeadless(badFE, HeadlessOptions{Width: 200, Height: 120})
		defer hfe.Close()
		if errs := hfe.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "ForEach") {
			t.Fatalf("expected error for direct ForEach inside WithTheme, got %v", errs)
		}

		badNil := newView(func(*Cx) Element {
			return WithTheme(DarkTheme(), nil)
		})
		hnil := NewHeadless(badNil, HeadlessOptions{Width: 200, Height: 120})
		defer hnil.Close()
		if errs := hnil.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "nil build") {
			t.Fatalf("expected error for nil WithTheme build callback, got %v", errs)
		}
	})
}

func TestWithThemeTextStyleResetAndLayerBoundary(t *testing.T) {
	outerFont := FontFamilies(FontMonospace)
	scopedFont := FontFamilies(FontSerif)
	scoped := *DarkTheme()
	scoped.FontFamily = scopedFont
	scoped.FontSize = 17
	scoped.Text = RGB(0xaabbcc)

	var dynColor Value[Color]
	dynColor.Set(RGB(0xff2200))

	var anchoredOpen = true
	anchorInner := *LightTheme()
	anchorInner.Text = RGB(0x123456)
	anchorInner.Surface = RGB(0xe1e2e3)

	v := newView(func(*Cx) Element {
		return Div().ID("outer").
			LayoutDirection(LayoutDirectionRightToLeft).
			Lang("ja").
			TextColor(RGB(0xdd0000)).
			FontSize(26).
			FontFamily(outerFont).
			Bold().
			LineHeight(1.8).
			PaintStyle(func(at FrameClock, s *Style) {
				s.TextColor(dynColor.Get(at))
			}).
			Child(
				WithTheme(&scoped, func(c *Cx) Element {
					return Div().ID("scoped").Child(
						Text("inside").ID("txt"),
					)
				}),
				func() Element {
					if !anchoredOpen {
						return nil
					}
					return Anchored(
						WithTheme(&anchorInner, func(*Cx) Element {
							return Div().ID("pop-root").Child(Text("in-pop").ID("ptxt"))
						}),
					)
				}(),
			)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	insideTxt := presentedNode(h, "outer/scoped/txt")
	if insideTxt.ts.color != scoped.Text {
		t.Fatalf("ts.color = %+v, want reset to scoped.Text %+v", insideTxt.ts.color, scoped.Text)
	}
	if insideTxt.ts.size != scoped.FontSize {
		t.Fatalf("ts.size = %v, want reset to scoped.FontSize %v", insideTxt.ts.size, scoped.FontSize)
	}
	if insideTxt.ts.family != scopedFont.id {
		t.Fatalf("ts.family = %v, want reset to scopedFont %v", insideTxt.ts.family, scopedFont.id)
	}
	if insideTxt.ts.weight != Regular {
		t.Fatalf("ts.weight = %v, want reset to Regular", insideTxt.ts.weight)
	}
	if insideTxt.ts.lineHeight != 0 {
		t.Fatalf("ts.lineHeight = %v, want reset to 0", insideTxt.ts.lineHeight)
	}
	if insideTxt.ts.layoutDirection != LayoutDirectionRightToLeft {
		t.Fatalf("ts.layoutDirection = %v, want preserved RTL", insideTxt.ts.layoutDirection)
	}
	if insideTxt.ts.lang != internLang("ja") {
		t.Fatalf("ts.lang = %v, want preserved ja", insideTxt.ts.lang)
	}

	// Changing outer dynamic PaintStyle textColor must NOT bleed across WithTheme boundary.
	h.do(func() { dynColor.Set(RGB(0x00ff44)) })
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		if got := f.effectiveTextColor(f.byID.get("outer/scoped/txt")); got != scoped.Text {
			t.Fatalf("dyn PaintStyle bled across WithTheme boundary: effectiveTextColor=%+v, want %+v", got, scoped.Text)
		}
		// buildLayers must NOT overwrite inner WithTheme's non-inherited textColorLayers / themeScopes on pop-root.
		popRoot := f.byID.get("outer/pop-root")
		popTxt := f.byID.get("outer/pop-root/ptxt")
		if boundary, ok := f.textColorLayers[popRoot]; !ok || boundary.inherited || boundary.base != anchorInner.Text {
			t.Fatalf("buildLayers overwrote inner WithTheme textColorLayers: %+v (ok=%v)", boundary, ok)
		}
		if got := f.effectiveTextColor(popTxt); got != anchorInner.Text {
			t.Fatalf("pop-root child effectiveTextColor = %+v, want %+v", got, anchorInner.Text)
		}
		if gotTh := f.effectiveTheme(popRoot, f.rootTheme); gotTh == nil || gotTh.Surface != anchorInner.Surface {
			t.Fatalf("buildLayers overwrote pop-root themeScopes: got %+v, want %+v", gotTh, anchorInner.Surface)
		}
	})
}

func TestWithThemeRollbackAndRepaintShallowCopyIsolation(t *testing.T) {
	failNext := false
	useDark := true

	v := newView(func(cx *Cx) Element {
		th := DarkTheme()
		if !useDark {
			th = LightTheme()
		}
		d := Div().ID("root").Child(
			WithTheme(th, func(*Cx) Element {
				return Div().ID("card").Child(
					Button("btn", "HoverMe").OnClick(func(cc *Cx) {
						_ = cc.Theme()
					}),
				)
			}),
		)
		if failNext {
			d.Child(Div().ID("dup"), Div().ID("dup"))
		}
		return d
	})

	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 240, ManualClock: true})
	defer h.Close()
	noErrors(t, h)

	var committed *frame
	var committedThemeLen int
	h.do(func() {
		committed = h.w.presented
		committedThemeLen = len(committed.themeScopes)
	})

	// Trigger failed candidate frame switching to light theme: presented must remain completely untouched.
	h.do(func() {
		failNext = true
		useDark = false
		h.w.invalidate(v)
	})
	if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "duplicate element ID") {
		t.Fatalf("expected duplicate ID error, got %v", h.Errors())
	}
	errCountAfterDup := len(h.Errors())
	h.do(func() {
		if h.w.presented != committed {
			t.Fatal("failed candidate replaced presented frame")
		}
		if len(h.w.presented.themeScopes) != committedThemeLen {
			t.Fatalf("failed candidate mutated presented.themeScopes len %d -> %d", committedThemeLen, len(h.w.presented.themeScopes))
		}
		btn := h.w.presented.byID.get("root/card/btn")
		if th := h.w.presented.effectiveTheme(btn, h.w.presented.rootTheme); th.Background != DarkTheme().Background {
			t.Fatalf("presented theme after failed candidate = %+v, want DarkTheme", th.Background)
		}
	})

	// Clear error condition and settle, then hover button to verify repaint / restyle resolves dark theme without mutating committed map.
	h.do(func() {
		failNext = false
		useDark = true
		h.w.invalidate(v)
	})
	if got := len(h.Errors()); got != errCountAfterDup {
		t.Fatalf("recovery after failed build produced new errors: %v", h.Errors()[errCountAfterDup:])
	}
	var beforeHover *frame
	rendersBeforeHover := h.Renders()
	h.do(func() { beforeHover = h.w.presented })

	bb := windowBoundsOf(h, "root/card/btn")
	h.MoveAt(bb.X+bb.Width/2, bb.Y+bb.Height/2)
	h.Advance(200 * time.Millisecond)
	if got := len(h.Errors()); got != errCountAfterDup {
		t.Fatalf("hover after failed build produced new errors: %v", h.Errors()[errCountAfterDup:])
	}
	if got := h.Renders(); got != rendersBeforeHover {
		t.Fatalf("hover inside dark WithTheme triggered full rebuild: renders %d -> %d", rendersBeforeHover, got)
	}
	h.do(func() {
		f := h.w.presented
		if !f.repainted {
			t.Fatal("hover did not use lightweight repaint path")
		}
		if f.root != beforeHover.root {
			t.Fatal("lightweight repaint replaced presented root node")
		}
		if !maps.Equal(f.themeScopes, beforeHover.themeScopes) {
			t.Fatalf("lightweight repaint altered committed themeScopes: got %v, want %v", f.themeScopes, beforeHover.themeScopes)
		}
		btn := f.byID.get("root/card/btn")
		eff := f.effectiveStyle(btn)
		if eff.bg == LightTheme().SurfaceHover {
			t.Fatalf("hovered button inside dark WithTheme used light hover Bg %+v", eff.bg)
		}
		if eff.bg != DarkTheme().SurfaceHover {
			t.Fatalf("hovered button inside dark WithTheme effective Bg = %+v, want DarkTheme.SurfaceHover %+v", eff.bg, DarkTheme().SurfaceHover)
		}
	})
}

func TestWithThemeCachesEmbedComponentMemoObservedForEach(t *testing.T) {
	dark := *DarkTheme()
	brand := *DarkTheme()
	brand.Accent = RGB(0x44cc88)

	// 1. Shared pointer component placed under both Light and Dark themes isolates via componentSite.
	var sharedBuilds int
	sharedComp := &testThemeComponent{id: "shared", builds: &sharedBuilds}

	// 2. Embed(View) reading Theme (invalidated by causeTheme) vs static Embed(View) (keeps Render).
	var readViewRenders, staticViewRenders int
	var readViewAccent Color
	readView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			readViewRenders++
		}
		th := cx.Theme()
		readViewAccent = th.Accent
		return Div().ID("rv").Background(th.Accent).Child(Text("rv"))
	})
	staticView := newView(func(cx *Cx) Element {
		if !cx.w.rechecking && !cx.w.verifying() {
			staticViewRenders++
		}
		return Div().ID("sv").Child(
			// Anonymous div inside WithTheme tests themeScopes replay across keepView / copyShared!
			Div().Child(Text("static")),
			Button("sv-btn", "Btn"),
		)
	})

	// 3. Memo & Observed inside WithTheme + Observed enclosing WithTheme(FixedDark)->Memo.
	resetTestObsThemeState()
	var memoBuilds int
	var memoTh *Theme
	obsComp := &testObservedThemeComp{id: "obs", slotIdx: 1}
	barrierComp := &testObservedBarrierComp{id: "bar", slotIdx: 2, memoSlot: 3}

	// 4. Value[T] read inside WithTheme closure.
	var valInScope Value[string]
	valInScope.Set("v0")
	// 5. ForEach inside WithTheme.
	feModel := NewModel(func(s string) string { return s }, "k1", "k2")

	useBrand := false
	shiftBox := false
	outerLightAccent := false

	root := newView(func(cx *Cx) Element {
		th := &dark
		if useBrand {
			th = &brand
		}
		var padLeft float32
		if shiftBox {
			padLeft = 24
		}
		_ = outerLightAccent
		return Div().ID("root").Column().PaddingLeft(padLeft).Child(
			Div().ID("light-slot").Child(sharedComp),
			WithTheme(th, func(sc *Cx) Element {
				return Div().ID("dark-slot").Column().Child(
					sharedComp,
					Embed(readView),
					Embed(staticView),
					obsComp,
					barrierComp,
					Memo("m", func(mc *Cx) Element {
						if !mc.w.rechecking && !mc.w.verifying() {
							memoBuilds++
						}
						memoTh = mc.Theme()
						return Div().ID("memo-leaf").Background(memoTh.Accent)
					}),
					Text(valInScope.Get(sc)).ID("vtxt"),
					Div().ID("fe-wrap").Child(
						ForEach(feModel, func(fc *Cx, item string) Element {
							return Div().ID("item").Background(fc.Theme().Surface).Child(
								WithTheme(nil, func(*Cx) Element { return Text(item).ID("t") }),
							)
						}),
					),
				)
			}),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if readViewAccent != dark.Accent {
		t.Fatalf("readView Accent = %+v, want dark %+v", readViewAccent, dark.Accent)
	}
	lightShared := presentedNode(h, "root/light-slot/shared")
	darkShared := presentedNode(h, "root/dark-slot/shared")
	if lightShared.style.bg != LightTheme().Surface || darkShared.style.bg != dark.Surface {
		t.Fatalf("shared pointer component isolation failed: light=%+v dark=%+v", lightShared.style.bg, darkShared.style.bg)
	}
	if presentedNode(h, "root/dark-slot/vtxt").text != "v0" {
		t.Fatalf("Value.Get inside WithTheme mismatch")
	}

	// Value.Set updates text inside WithTheme.
	h.do(func() { valInScope.Set("v1") })
	noErrors(t, h)
	if presentedNode(h, "root/dark-slot/vtxt").text != "v1" {
		t.Fatalf("Value.Set inside WithTheme failed to update text")
	}

	// ForEach splice inside WithTheme keeps dark surface on existing row and applies dark to new row.
	h.do(func() { feModel.Append("k3") })
	noErrors(t, h)
	if presentedNode(h, "root/dark-slot/fe-wrap/k3/item").style.bg != dark.Surface {
		t.Fatalf("appended ForEach item did not inherit dark Surface")
	}

	// Shift layout to trigger copyShared on kept views containing static WithTheme children.
	prevReadRenders, prevStaticRenders := readViewRenders, staticViewRenders
	prevMemoBuilds, prevObsBuilds := memoBuilds, testObsThemeCounts[1]
	update(h, root, func() { shiftBox = true })
	noErrors(t, h)
	if readViewRenders != prevReadRenders || staticViewRenders != prevStaticRenders {
		t.Fatalf("layout shift falsely re-rendered child views")
	}
	if memoBuilds != prevMemoBuilds || testObsThemeCounts[1] != prevObsBuilds {
		t.Fatalf("layout shift falsely rebuilt Memo/Observed: memo=%d->%d obs=%d->%d",
			prevMemoBuilds, memoBuilds, prevObsBuilds, testObsThemeCounts[1])
	}
	if presentedNode(h, "root/dark-slot/sv/sv-btn").style.bg != dark.Surface {
		t.Fatalf("kept/shifted staticView Button lost dark Surface after shift")
	}

	// Now switch scoped theme from dark -> brand (only Accent changes, Text/FontSize/FontFamily unchanged!).
	// readView, darkShared, obsComp, memo MUST all invalidate and receive &brand;
	// staticView (did not call Theme()) MUST NOT re-Render, AND barrierComp MUST NOT spuriously rebuild!
	prevStaticRenders = staticViewRenders
	prevBarrierObs := testObsThemeCounts[2]
	prevBarrierMemo := testObsThemeCounts[3]
	update(h, root, func() { useBrand = true })
	noErrors(t, h)

	if staticViewRenders != prevStaticRenders {
		t.Fatalf("staticView (no Theme read) re-rendered on Accent-only scope switch: %d -> %d", prevStaticRenders, staticViewRenders)
	}
	if readViewRenders == prevReadRenders || readViewAccent != brand.Accent {
		t.Fatalf("readView missed Accent-only scope switch: renders=%d->%d accent=%+v", prevReadRenders, readViewRenders, readViewAccent)
	}
	if memoBuilds == prevMemoBuilds || memoTh.Accent != brand.Accent {
		t.Fatalf("Memo inside WithTheme missed scope switch: builds=%d->%d accent=%+v", prevMemoBuilds, memoBuilds, memoTh.Accent)
	}
	if testObsThemeCounts[1] == prevObsBuilds || testObsLastThemes[1].Accent != brand.Accent {
		t.Fatalf("Observed inside WithTheme missed scope switch: builds=%d->%d accent=%+v", prevObsBuilds, testObsThemeCounts[1], testObsLastThemes[1].Accent)
	}
	if testObsThemeCounts[2] != prevBarrierObs || testObsThemeCounts[3] != prevBarrierMemo {
		t.Fatalf("Observed wrapping fixed WithTheme(Dark)->Memo unnecessarily invalidated on outer switch")
	}
	if presentedNode(h, "root/light-slot/shared").style.bg != LightTheme().Surface {
		t.Fatal("light shared component changed when dark slot switched")
	}
	if presentedNode(h, "root/dark-slot/memo-leaf").style.bg != brand.Accent {
		t.Fatalf("memo leaf Bg = %+v, want brand.Accent %+v", presentedNode(h, "root/dark-slot/memo-leaf").style.bg, brand.Accent)
	}
	// Switching back to dark reuses the same componentSite alias in place without accumulating entries.
	var sitesCountBrand int
	h.do(func() { sitesCountBrand = len(h.w.componentSites) })
	update(h, root, func() { useBrand = false })
	noErrors(t, h)
	h.do(func() {
		if len(h.w.componentSites) != sitesCountBrand {
			t.Fatalf("componentSites grew across same-position theme switch: %d -> %d", sitesCountBrand, len(h.w.componentSites))
		}
	})
}

func TestWithThemeControlsOverlaysMotionEventsAndMeasureText(t *testing.T) {
	lightFont := FontFamilies(FontSansSerif)
	scopedFont := FontFamilies(FontMonospace)
	dark := *DarkTheme()
	dark.FontFamily = scopedFont
	dark.FontSize = 18
	dark.Selection = RGB(0x2266aa)
	dark.Focus = RGB(0xffaa00)

	var lightMeasure, darkMeasure Size
	var listItemClickTheme, btnClickTheme, rowActivateTheme *Theme
	var selectOptThemes []*Theme

	listItems := NewModel(func(s string) string { return s }, "Row0", "Row1")
	listSel := 0
	selIdx := 0
	openPopover := true
	useDarkOverlay := true
	inLeft := true
	ghostPresent := true

	v := newView(func(cx *Cx) Element {
		lightMeasure = cx.MeasureText("HelloWorld", TextStyle{})
		ovTh := &dark
		if !useDarkOverlay {
			ovTh = LightTheme()
		}
		var moveBox Element
		moveBox = Div().ID("mover").Size(20).AnimateLayout().Transition(120 * time.Millisecond).AnimateLayoutAs("k1").Background(cx.Theme().Accent)

		leftChild := WithTheme(&dark, func(dc *Cx) Element {
			darkMeasure = dc.MeasureText("HelloWorld", TextStyle{})
			col := Div().ID("dark-card").Column().Gap(6).Child(
				Button("dbtn", "Action").OnClick(func(cc *Cx) {
					btnClickTheme = cc.Theme()
				}),
				List("dlist", listItems, func(lc *Cx, item string, i int) Element {
					return Text(item).ID("lbl")
				}).RowHeight(24).Height(50).Selected(listSel).OnSelect(func(lc *Cx, i int) {
					listItemClickTheme = lc.Theme()
					listSel = i
				}).OnActivate(func(lc *Cx, i int) {
					rowActivateTheme = lc.Theme()
				}),
				SelectStrings("dsel", []string{"One", "Two"}).SelectedKey([]string{"One", "Two"}[selIdx]).
					OptionContent(func(scx *Cx, item string, st OptionState) Element {
						selectOptThemes = append(selectOptThemes, scx.Theme())
						return Div().ID("opt-" + item).Background(scx.Theme().Surface).Child(Text("O"))
					}).
					OnSelect(func(_ *Cx, _ string, item string) {
						if item == "Two" {
							selIdx = 1
						} else {
							selIdx = 0
						}
					}),
				Div().ID("dscroll").Height(40).OverflowYScroll().Child(Div().Height(200)),
			)
			if inLeft {
				col.Child(WithTheme(ovTh, func(*Cx) Element {
					return Div().ID("mover-slot").Child(moveBox)
				}))
			}
			if openPopover {
				col.Child(Div().ID("pop-wrap").Child(
					Button("anchor-pop", "Open").OnClick(func(*Cx) {}),
					Popover("dpop").Label("Dark Popover").Content(
						Text("PopBody").ID("pop-txt"),
					),
				))
			}
			if ghostPresent {
				col.Child(Div().ID("ghost-box").Size(16).Exit(Fade).Transition(120 * time.Millisecond).Background(dc.Theme().Danger))
			}
			return col
		})

		rightChild := Div().ID("right-slot").Column()
		if !inLeft {
			rightChild.Child(Div().ID("mover-right").Size(20).AnimateLayout().AnimateLayoutAs("k1").Background(cx.Theme().Accent))
		}

		return Div().ID("root").Row().Gap(12).Child(leftChild, rightChild)
	})

	h := NewHeadless(v, HeadlessOptions{
		Width: 640, Height: 480, ManualClock: true,
		verifyIncremental: true,
	})
	defer h.Close()
	h.Run(func(a *App) { a.setScrollbarPreference(platform.ScrollbarAutoHide) })
	_ = lightFont
	noErrors(t, h)

	// MeasureText inside WithTheme(FontSize=18) must be larger than outer LightTheme(FontSize=14).
	if darkMeasure.Width <= lightMeasure.Width || darkMeasure.Height <= lightMeasure.Height {
		t.Fatalf("MeasureText did not apply scoped font size/family: dark=%+v light=%+v", darkMeasure, lightMeasure)
	}

	// List selection Bg and Hover closure inside dark WithTheme must use dark tokens.
	row0 := presentedNode(h, "root/dark-card/dlist/Row0")
	row1 := presentedNode(h, "root/dark-card/dlist/Row1")
	if row0.style.bg != dark.Selection {
		t.Fatalf("List selected row Bg = %+v, want dark.Selection %+v", row0.style.bg, dark.Selection)
	}
	r1b := windowBoundsOf(h, "root/dark-card/dlist/Row1")
	h.MoveAt(r1b.X+r1b.Width/2, r1b.Y+r1b.Height/2)
	noErrors(t, h)
	row1 = presentedNode(h, "root/dark-card/dlist/Row1")
	if row1.style.bg != dark.SurfaceHover {
		t.Fatalf("List hovered row Bg = %+v, want dark.SurfaceHover %+v", row1.style.bg, dark.SurfaceHover)
	}

	// Select lower + OptionContent received dark snapshot; opening it puts Surface in dark.
	if len(selectOptThemes) == 0 || selectOptThemes[len(selectOptThemes)-1].Background != dark.Background {
		t.Fatalf("Select OptionContent theme mismatch: got %+v", selectOptThemes)
	}
	sb := windowBoundsOf(h, "root/dark-card/dsel")
	h.ClickAt(sb.X+sb.Width/2, sb.Y+sb.Height/2)
	noErrors(t, h)
	optLayer := presentedNode(h, "root/dark-card/dsel/options")
	if optLayer == nil || optLayer.style.bg != dark.Surface {
		t.Fatalf("open Select layer Bg = %+v, want dark.Surface %+v", optLayer, dark.Surface)
	}

	// Popover inherited anchor's WithTheme and updates live while open.
	popTxt := presentedNode(h, "root/dark-card/pop-wrap/dpop/pop-txt")
	if popTxt == nil || popTxt.ts.color != dark.Text {
		t.Fatalf("open Popover text color = %+v, want dark.Text %+v", popTxt, dark.Text)
	}
	// Close select popup by clicking card button and verify event callback reads committed w.presented theme.
	// Even if App.SetTheme happens before commit/on presented, callback sees presented snapshot!
	dbtnB := windowBoundsOf(h, "root/dark-card/dbtn")
	h.ClickAt(dbtnB.X+dbtnB.Width/2, dbtnB.Y+dbtnB.Height/2)
	noErrors(t, h)
	if btnClickTheme == nil || btnClickTheme.Background != dark.Background {
		t.Fatalf("button OnClick Theme() = %+v, want committed dark theme", btnClickTheme)
	}

	// List click & keyboard activation deliver committed dark theme to OnSelect / OnActivate.
	h.ClickAt(r1b.X+r1b.Width/2, r1b.Y+r1b.Height/2)
	noErrors(t, h)
	if listItemClickTheme == nil || listItemClickTheme.Background != dark.Background {
		t.Fatalf("List OnSelect Theme() = %+v, want dark", listItemClickTheme)
	}
	if err := h.Press("enter"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	if rowActivateTheme == nil || rowActivateTheme.Background != dark.Background {
		t.Fatalf("List OnActivate Theme() = %+v, want dark", rowActivateTheme)
	}

	// FocusRing fading on blur uses target node's local theme, and Scrollbar inside dark uses local timing.
	h.Focus("root/dark-card/dbtn")
	noErrors(t, h)
	// Blur away and advance clock to verify FocusRing fading channel does not crash and follows dark theme.
	h.Focus("root/dark-card/dlist")
	h.Advance(30 * time.Millisecond)
	noErrors(t, h)

	// SharedLayout moving across themes + Exit ghost returning uses target node local theme.
	update(h, v, func() { inLeft = false; ghostPresent = false })
	h.Advance(30 * time.Millisecond)
	noErrors(t, h)
	update(h, v, func() { ghostPresent = true })
	h.Advance(30 * time.Millisecond)
	noErrors(t, h)
}

func TestWithThemeOfflineGPUPixels(t *testing.T) {
	light := *LightTheme()
	dark := *DarkTheme()

	tfEmpty := ""
	tfSelected := "SelectedText"
	popOpen := true

	v := newView(func(*Cx) Element {
		return Div().ID("win-bg").Column().Padding(16).Gap(12).Background(light.Background).Child(
			Text("Outer Light Label").ID("outer-txt"),
			WithTheme(&dark, func(*Cx) Element {
				col := Div().ID("dark-card").Column().Padding(16).Gap(10).Background(dark.Surface).Radius(8).Child(
					Text("Dark Card Title").ID("card-title"),
					Button("card-btn", "Primary").Primary(),
					TextField("card-tf-empty", tfEmpty).Placeholder("Hint"),
					TextField("card-tf-sel", tfSelected),
					Div().ID("card-scroll").Height(48).Width(200).OverflowYScroll().Child(
						Div().Height(240).Width(180).Background(dark.Surface).Child(Text("Scroll content")),
					),
				)
				if popOpen {
					col.Child(Div().ID("pop-host").Child(
						Button("pop-anchor", "Menu"),
						Popover("card-pop").Label("Dark Popover").Content(
							Div().ID("pop-content").Padding(8).Child(Text("In Popover").ID("pop-lbl")),
						),
					))
				}
				return col
			}),
		)
	})

	h := NewHeadless(v, HeadlessOptions{
		Width: 520, Height: 480, Scale: 1,
		verifyIncremental: true,
	})
	defer h.Close()
	h.Run(func(a *App) {
		a.setScrollbarPreference(platform.ScrollbarAlways)
		a.SetTheme(&light)
	})
	// Focus primary button so FocusRing renders in dark.Focus, and verify selection/placeholder/scrollbar/popover pixels.
	h.do(func() {
		h.w.focusVisible = true
		h.w.setFocus("win-bg/dark-card/card-btn", true)
	})
	h.Settle()
	noErrors(t, h)

	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}

	toRGB := func(c Color) [3]uint8 {
		return [3]uint8{uint8(c.R*255 + 0.5), uint8(c.G*255 + 0.5), uint8(c.B*255 + 0.5)}
	}
	closeRGB := func(a, b [3]uint8, tol int) bool {
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < -tol || d > tol {
				return false
			}
		}
		return true
	}
	maxDiff := func(a, b [3]uint8) int {
		best := 0
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > best {
				best = d
			}
		}
		return best
	}
	relLum := func(c [3]uint8) float64 {
		lin := func(u uint8) float64 {
			v := float64(u) / 255.0
			if v <= 0.04045 {
				return v / 12.92
			}
			return math.Pow((v+0.055)/1.055, 2.4)
		}
		return 0.2126*lin(c[0]) + 0.7152*lin(c[1]) + 0.0722*lin(c[2])
	}
	contrastRatio := func(a, b [3]uint8) float64 {
		la, lb := relLum(a), relLum(b)
		if la < lb {
			la, lb = lb, la
		}
		return (la + 0.05) / (lb + 0.05)
	}
	at := func(x, y float32) [3]uint8 {
		px := img.RGBAAt(int(math.Round(float64(x))), int(math.Round(float64(y))))
		return [3]uint8{px.R, px.G, px.B}
	}

	// 1. Outer window background is LightTheme.Background.
	if got := at(6, 6); !closeRGB(got, toRGB(light.Background), 4) {
		t.Fatalf("outer background pixel = %v, want light %v", got, toRGB(light.Background))
	}
	// 2. Card surface interior is DarkTheme.Surface (no light bleed).
	card := presentedNode(h, "win-bg/dark-card")
	if got := at(card.bounds.X+6, card.bounds.Y+6); !closeRGB(got, toRGB(dark.Surface), 4) {
		t.Fatalf("dark card interior pixel = %v, want dark.Surface %v", got, toRGB(dark.Surface))
	}
	// 3. Bare Text inside dark card renders high-contrast light glyphs (not dark.Background or light black ink).
	title := presentedNode(h, "win-bg/dark-card/card-title")
	maxInkContrast := 0.0
	for y := int(title.bounds.Y); y < int(title.bounds.Y+title.bounds.Height); y++ {
		for x := int(title.bounds.X); x < int(title.bounds.X+title.bounds.Width); x++ {
			c := at(float32(x), float32(y))
			if cr := contrastRatio(c, toRGB(dark.Surface)); cr > maxInkContrast {
				maxInkContrast = cr
			}
		}
	}
	if maxInkContrast < 4.5 {
		t.Fatalf("dark card bare text contrast = %.2f < 4.5 (black-on-dark leak?)", maxInkContrast)
	}
	// 4. Primary Button interior renders dark.AccentFill and focus ring renders dark.Focus blend near border.
	btn := presentedNode(h, "win-bg/dark-card/card-btn")
	if got := at(btn.bounds.X+4, btn.bounds.Y+4); !closeRGB(got, toRGB(dark.AccentFill), 4) {
		t.Fatalf("dark primary button pixel = %v, want dark.AccentFill %v", got, toRGB(dark.AccentFill))
	}
	// 5. Scrollbar thumb inside dark scroller has visible contrast vs dark.Surface and uses dark.BorderStrong.
	scroller := presentedNode(h, "win-bg/dark-card/card-scroll")
	scrollThumbHits := 0
	for y := int(scroller.bounds.Y); y < int(scroller.bounds.Y+scroller.bounds.Height); y++ {
		for x := int(scroller.bounds.X + scroller.bounds.Width - 12); x < int(scroller.bounds.X+scroller.bounds.Width); x++ {
			if maxDiff(at(float32(x), float32(y)), toRGB(dark.Surface)) >= 12 {
				scrollThumbHits++
			}
		}
	}
	if scrollThumbHits < 15 {
		t.Fatalf("dark scrollbar rendered only %d non-surface pixels (want >= 15)", scrollThumbHits)
	}
	// 6. Popover inside dark card renders dark.Surface (never light surface 0xffffff).
	popContent := presentedNode(h, "win-bg/dark-card/pop-host/card-pop/pop-content")
	if got := at(popContent.bounds.X+2, popContent.bounds.Y+2); !closeRGB(got, toRGB(dark.Surface), 4) {
		t.Fatalf("dark card Popover pixel = %v, want dark.Surface %v", got, toRGB(dark.Surface))
	}
	blendOver := func(fg, bg Color) [3]uint8 {
		a := float64(fg.A)
		return [3]uint8{
			uint8(math.Round((float64(fg.R)*a + float64(bg.R)*(1-a)) * 255)),
			uint8(math.Round((float64(fg.G)*a + float64(bg.G)*(1-a)) * 255)),
			uint8(math.Round((float64(fg.B)*a + float64(bg.B)*(1-a)) * 255)),
		}
	}
	// 7. Focus ring around focused primary button shows blended dark.Focus tint along outer border.
	btnB := btn.bounds
	focusHit := false
	focusWant := blendOver(dark.Focus, dark.Surface)
	for x := int(btnB.X) - 2; x <= int(btnB.X+btnB.Width)+2; x++ {
		for _, y := range []int{int(btnB.Y) - 2, int(btnB.Y) - 1, int(btnB.Y + btnB.Height), int(btnB.Y+btnB.Height) + 1} {
			if y < 0 || x < 0 {
				continue
			}
			px := at(float32(x), float32(y))
			if closeRGB(px, focusWant, 8) {
				focusHit = true
				break
			}
		}
		if focusHit {
			break
		}
	}
	if !focusHit {
		t.Fatalf("focused button inside dark card showed no FocusRing tint near blended dark.Focus %v", focusWant)
	}
	// 8. Empty TextField inside dark card renders dark.Surface background and muted dark.TextMuted placeholder ink.
	tfEmptyNode := presentedNode(h, "win-bg/dark-card/card-tf-empty")
	if got := at(tfEmptyNode.bounds.X+tfEmptyNode.bounds.Width-4, tfEmptyNode.bounds.Y+tfEmptyNode.bounds.Height/2); !closeRGB(got, toRGB(dark.Surface), 4) {
		t.Fatalf("dark TextField background pixel = %v, want dark.Surface %v", got, toRGB(dark.Surface))
	}
	placeholderHits := 0
	for y := int(tfEmptyNode.bounds.Y) + 2; y < int(tfEmptyNode.bounds.Y+tfEmptyNode.bounds.Height)-2; y++ {
		for x := int(tfEmptyNode.bounds.X) + 4; x < int(tfEmptyNode.bounds.X+60); x++ {
			px := at(float32(x), float32(y))
			if maxDiff(px, toRGB(dark.Surface)) >= 12 {
				placeholderHits++
			}
		}
	}
	if placeholderHits < 5 {
		t.Fatalf("dark TextField placeholder rendered only %d ink pixels (want >= 5)", placeholderHits)
	}
	// 9. Focused TextField selection inside dark card renders blended dark.Selection highlight (not LightTheme.Selection).
	popOpen = false
	h.do(func() {
		h.w.invalidate(v)
		h.w.focusVisible = false
		h.w.setFocus("win-bg/dark-card/card-tf-sel", false)
	})
	h.Settle()
	if err := h.Press("mod-a"); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	noErrors(t, h)
	selImg, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	tfSelNode := presentedNode(h, "win-bg/dark-card/card-tf-sel")
	selWant := blendOver(dark.Selection, dark.Surface)
	selHit := false
	for y := int(tfSelNode.bounds.Y) + 4; y < int(tfSelNode.bounds.Y+tfSelNode.bounds.Height)-4; y++ {
		for x := int(tfSelNode.bounds.X) + 6; x < int(tfSelNode.bounds.X+50); x++ {
			px := selImg.RGBAAt(x, y)
			rgb := [3]uint8{px.R, px.G, px.B}
			if closeRGB(rgb, selWant, 6) {
				selHit = true
				break
			}
		}
		if selHit {
			break
		}
	}
	if !selHit {
		t.Fatalf("dark TextField selection showed no highlight matching blended dark.Selection %v", selWant)
	}
}

func TestWithThemeR1Regressions(t *testing.T) {
	dark := *DarkTheme()
	brand := *DarkTheme()
	brand.Accent = RGB(0x22bb77)
	brand.Surface = RGB(0x182622)
	brand.Text = RGB(0xdfffe8)

	// 1. ForEach without Value reads with non-nil WithTheme inside retained rows:
	//    incremental append preserves dark theme, and empty-key error rollback preserves d.hasThemeScopes.
	t.Run("foreach_no_value_incremental_and_error_recovery", func(t *testing.T) {
		cm := &customTestModel{items: []customRingItem{
			{id: "r0", text: "zero"},
			{id: "r1", text: "one"},
		}}
		outerRenders := 0
		rowBuilds := map[string]int{}
		root := newView(func(cx *Cx) Element {
			if !cx.w.rechecking && !cx.w.verifying() {
				outerRenders++
			}
			return Div().ID("root").Column().Child(
				Div().ID("fe-box").Column().Child(
					ForEach[customRingItem](cm, func(_ *Cx, it customRingItem) Element {
						if cx.w == nil || (!cx.w.rechecking && !cx.w.verifying()) {
							rowBuilds[it.id]++
						}
						return WithTheme(&dark, func(rc *Cx) Element {
							return Div().ID("row").Background(rc.Theme().Surface).Child(Text(it.text).ID("lbl"))
						})
					}).ID("rows"),
				),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		rendersAfterFirst := outerRenders
		r0BuildsAfterFirst := rowBuilds["r0"]

		h.do(func() {
			cm.items = append(cm.items, customRingItem{id: "r2", text: "two"})
			cm.NotifyInserted(2, 1)
		})
		noErrors(t, h)
		if outerRenders != rendersAfterFirst {
			t.Fatalf("ForEach incremental append forced outer view rebuild: %d -> %d", rendersAfterFirst, outerRenders)
		}
		if rowBuilds["r0"] != r0BuildsAfterFirst {
			t.Fatalf("unmodified row r0 rebuilt on splice append: %d -> %d", r0BuildsAfterFirst, rowBuilds["r0"])
		}
		if got := presentedNode(h, "root/fe-box/rows/r2/row").style.bg; got != dark.Surface {
			t.Fatalf("incrementally appended ForEach row Bg = %+v, want dark.Surface %+v", got, dark.Surface)
		}
		if got := presentedNode(h, "root/fe-box/rows/r2/row/lbl").ts.color; got != dark.Text {
			t.Fatalf("incrementally appended ForEach row text color = %+v, want dark.Text %+v", got, dark.Text)
		}

		// Trigger empty-key splice error abort and then recover cleanly; retained row r0's hasThemeScopes must survive.
		h.do(func() {
			cm.items = append(cm.items, customRingItem{id: "", text: "bad"})
			cm.NotifyInserted(3, 1)
		})
		if len(h.Errors()) == 0 || !strings.Contains(h.Errors()[0].Error(), "must not be empty") {
			t.Fatalf("expected empty ForEach key error, got %v", h.Errors())
		}
		var abortCheckErr string
		h.do(func() {
			if len(h.w.forEaches) == 0 {
				abortCheckErr = "expected committed forEach slot after error rollback"
				return
			}
			for _, slot := range h.w.forEaches {
				if slot.committedBuilt.build != nil || slot.committedBuilt.output == 0 || slot.committedBuilt.parentOutput == 0 {
					abortCheckErr = fmt.Sprintf("ForEach splice error abort unexpected committed boundary state: slot=%+v committedBuilt=%+v", slot.slotKey, slot.committedBuilt)
					return
				}
				if r0 := slot.committedByKey["r0"]; r0 == nil || r0.committedCache != nil || r0.committedBuilt.build != nil || r0.committedNode != nil || r0.committedBuilt.output == 0 {
					abortCheckErr = fmt.Sprintf("ForEach splice error abort unexpected retained row r0 state: r0=%+v", r0)
					return
				}
			}
		})
		if abortCheckErr != "" {
			t.Fatal(abortCheckErr)
		}
		errCount := len(h.Errors())
		h.do(func() {
			cm.items = cm.items[:3]
			cm.NotifyRemoved(3, 1)
		})
		if len(h.Errors()) != errCount {
			t.Fatalf("unexpected errors recovering ForEach: %v", h.Errors()[errCount:])
		}
		// Unchanged row r0 keeps its committed KeyedModel version across failed-frame recovery, so
		// recovery does 0 row rebuilds and subsequent splices continue reusing r0.
		r0BuildsAfterRecovery := rowBuilds["r0"]
		if r0BuildsAfterRecovery != r0BuildsAfterFirst {
			t.Fatalf("unexpected row r0 rebuild count on splice error recovery: %d, want %d (0 rebuilds of unchanged row)", r0BuildsAfterRecovery, r0BuildsAfterFirst)
		}
		h.do(func() {
			cm.items = append(cm.items, customRingItem{id: "r3", text: "three"})
			cm.NotifyInserted(3, 1)
		})
		if len(h.Errors()) != errCount {
			t.Fatalf("unexpected errors appending r3 after recovery: %v", h.Errors()[errCount:])
		}
		if rowBuilds["r0"] != r0BuildsAfterRecovery {
			t.Fatalf("retained row r0 rebuilt on post-recovery splice append: %d -> %d", r0BuildsAfterRecovery, rowBuilds["r0"])
		}
		var themeErr string
		h.do(func() {
			f := h.w.presented
			r0Node := f.byID.get("root/fe-box/rows/r0/row")
			if r0Node == nil || f.effectiveTheme(r0Node, f.rootTheme).Background != dark.Background {
				themeErr = "retained ForEach row lost dark theme after error recovery"
			}
		})
		if themeErr != "" {
			t.Fatal(themeErr)
		}
		if got := presentedNode(h, "root/fe-box/rows/r0/row/lbl").ts.color; got != dark.Text {
			t.Fatalf("recovered ForEach row text color = %+v, want dark.Text %+v", got, dark.Text)
		}
	})

	// 2 & 3. Child rebuildPath / detachNodeBuild preserves outer WithTheme boundary and
	//        double-nested WithTheme across Embed keeps innermost-wins across keepView frames.
	t.Run("rebuild_path_detach_and_nested_embed_innermost_wins", func(t *testing.T) {
		var childText Value[string]
		childText.Set("c0")
		var childHeight Value[float32]
		childHeight.Set(24)

		directChild := newView(func(cx *Cx) Element {
			th := cx.Theme()
			return Div().ID("direct").Background(th.Surface).Height(childHeight.Get(cx)).Child(
				Text(childText.Get(cx)).ID("txt"),
			)
		})
		wrappedChild := newView(func(cx *Cx) Element {
			th := cx.Theme()
			return Div().ID("wchild").Height(childHeight.Get(cx)).Background(th.Accent).Child(Text("w"))
		})
		innerThemedView := newView(func(*Cx) Element {
			return WithTheme(&brand, func(ic *Cx) Element {
				return Div().ID("nested-root").Background(ic.Theme().Surface).Child(Text("inner").ID("lbl"))
			})
		})

		siblingTick := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(&dark, func(*Cx) Element { return Embed(directChild) }),
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("mid-box").Column().Child(Embed(wrappedChild))
				}),
				WithTheme(&dark, func(*Cx) Element { return Embed(innerThemedView) }),
				Div().ID("sib").Child(Text(fmt.Sprintf("%d", siblingTick))),
			)
		})

		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Initial innermost-wins check across Embed boundary sharing same *nodeBuild.
		if got := presentedNode(h, "root/nested-root").style.bg; got != brand.Surface {
			t.Fatalf("initial double-nested Embed Bg = %+v, want brand.Surface %+v", got, brand.Surface)
		}

		// Sibling-only update keeps innerThemedView/directChild/wrappedChild via keepView/rebuildPath;
		// collectRestoredThemeScopes must replay inner before outer so brand still wins.
		update(h, root, func() { siblingTick = 1 })
		noErrors(t, h)
		if got := presentedNode(h, "root/nested-root").style.bg; got != brand.Surface {
			t.Fatalf("after keepView/rebuildPath, double-nested Embed Bg = %+v, want brand.Surface %+v", got, brand.Surface)
		}
		if got := presentedNode(h, "root/nested-root/lbl").ts.color; got != brand.Text {
			t.Fatalf("after keepView/rebuildPath, double-nested Embed text color = %+v, want brand.Text %+v", got, brand.Text)
		}

		// Update directChild & wrappedChild alone (via path rebuild + detachNodeBuild on mid-box).
		h.do(func() {
			childText.Set("c1")
			childHeight.Set(42)
		})
		noErrors(t, h)
		if got := presentedNode(h, "root/direct").style.bg; got != dark.Surface {
			t.Fatalf("rebuilt direct child root lost outer dark theme: %+v", got)
		}
		if got := presentedNode(h, "root/mid-box").ts.color; got != dark.Text {
			t.Fatalf("detached mid-box lost outer dark text color: %+v", got)
		}
		h.do(func() {
			f := h.w.presented
			if got := f.effectiveTheme(f.byID.get("root/mid-box"), f.rootTheme).Background; got != dark.Background {
				t.Fatalf("detached mid-box effectiveTheme = %+v, want dark %+v", got, dark.Background)
			}
			if got := f.effectiveTheme(f.byID.get("root/direct"), f.rootTheme).Background; got != dark.Background {
				t.Fatalf("rebuilt directChild effectiveTheme = %+v, want dark %+v", got, dark.Background)
			}
		})

		// Another keepView pass must retain remapped themeBoundaries on both nodes.
		update(h, root, func() { siblingTick = 2 })
		noErrors(t, h)
		h.do(func() {
			f := h.w.presented
			if got := f.effectiveTheme(f.byID.get("root/mid-box"), f.rootTheme).Background; got != dark.Background {
				t.Fatalf("kept mid-box after remap effectiveTheme = %+v, want dark", got)
			}
			if got := f.effectiveTheme(f.byID.get("root/direct"), f.rootTheme).Background; got != dark.Background {
				t.Fatalf("kept directChild after remap effectiveTheme = %+v, want dark", got)
			}
		})
	})

	// 4. Nested LightTheme zero-root Popover inside DarkTheme inside Light window does not inherit Dark anchor theme.
	t.Run("nested_zero_root_popover_matching_window_theme", func(t *testing.T) {
		light := LightTheme()
		v := newView(func(*Cx) Element {
			return Div().ID("win").Child(
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("dark-anchor").Child(
						Button("open", "Open"),
						WithTheme(LightTheme(), func(*Cx) Element {
							return Popover("light-pop").Label("Light Pop").Content(
								Div().ID("pop-body").Child(Text("LightText").ID("pop-txt")),
							)
						}),
					)
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		popRoot := presentedNode(h, "win/dark-anchor/light-pop")
		if popRoot.style.bg != light.Surface {
			t.Fatalf("nested Light Popover Bg = %+v, want light.Surface %+v", popRoot.style.bg, light.Surface)
		}
		popTxt := presentedNode(h, "win/dark-anchor/light-pop/pop-body/pop-txt")
		if popTxt.ts.color != light.Text {
			t.Fatalf("nested Light Popover text color = %+v, want light.Text %+v", popTxt.ts.color, light.Text)
		}
		h.do(func() {
			if got := h.w.presented.effectiveTheme(popRoot, h.w.presented.rootTheme).Background; got != light.Background {
				t.Fatalf("nested Light Popover effectiveTheme = %+v, want light.Background %+v", got, light.Background)
			}
		})
	})

	// 5. Select.OptionContent/ValueContent and buildNodeContext callbacks resolve cx.ID relative to view.
	t.Run("select_and_menu_cx_id_backward_compat", func(t *testing.T) {
		var optID, valID, ctxMenuID, textMenuID string
		var optTh, ctxMenuTh, textMenuTh *Theme
		child := newView(func(*Cx) Element {
			return Div().ID("panel").Child(
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("card").Column().Gap(8).Child(
						SelectStrings("sel", []string{"A", "B"}).SelectedKey("A").
							ValueContent(func(cx *Cx, selected []string) Element {
								valID = cx.ID("peer")
								return Text("A")
							}).
							OptionContent(func(cx *Cx, item string, _ OptionState) Element {
								optID = cx.ID("peer")
								optTh = cx.Theme()
								return Text("A")
							}),
						Div().ID("ctxbox").Width(80).Height(24).ContextMenu(func(cx *Cx) []MenuItem {
							ctxMenuID = cx.ID("peer")
							ctxMenuTh = cx.Theme()
							return []MenuItem{{Title: "CtxItem", OnSelect: func(*Cx) {}}}
						}).Child(Text("Ctx")),
						Text("Menu").ID("mtxt").Selectable().Menu(func(cx *Cx) []MenuItem {
							textMenuID = cx.ID("peer")
							textMenuTh = cx.Theme()
							return []MenuItem{{Title: "Item", OnSelect: func(*Cx) {}}}
						}),
					)
				}),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("app").Child(Embed(child))
		})
		h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, ManualClock: true})
		defer h.Close()
		noErrors(t, h)

		if err := h.Click("app/panel/card/sel"); err != nil {
			t.Fatal(err)
		}
		if err := h.Press("escape"); err != nil {
			t.Fatal(err)
		}
		if err := h.RightClick("app/panel/card/ctxbox"); err != nil {
			t.Fatal(err)
		}
		if err := h.Press("escape"); err != nil {
			t.Fatal(err)
		}
		h.Focus("app/panel/card/mtxt")
		if err := h.Press("enter"); err != nil {
			t.Fatal(err)
		}
		if valID != "app/peer" || optID != "app/peer" {
			t.Fatalf("Select callback cx.ID = value:%q option:%q, want view-relative %q", valID, optID, "app/peer")
		}
		if ctxMenuID != "app/peer" || textMenuID != "app/peer" {
			t.Fatalf("buildNodeContext cx.ID = ctx:%q text:%q, want view-relative %q", ctxMenuID, textMenuID, "app/peer")
		}
		if optTh == nil || optTh.Background != dark.Background {
			t.Fatalf("Select OptionContent Theme = %+v, want dark", optTh)
		}
		if ctxMenuTh == nil || ctxMenuTh.Background != dark.Background {
			t.Fatalf("ContextMenu Theme = %+v, want dark", ctxMenuTh)
		}
		if textMenuTh == nil || textMenuTh.Background != dark.Background {
			t.Fatalf("Text Menu Theme = %+v, want dark", textMenuTh)
		}
	})

	// 6. OnSizeChange firing between passes on candidate width change still observes dark committed theme.
	t.Run("on_size_change_pre_commit_dark_theme", func(t *testing.T) {
		boxW := float32(120)
		var sizeThemes []*Theme
		v := newView(func(*Cx) Element {
			return Div().ID("win").Child(
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("sized").Width(boxW).Height(24).OnSizeChange(func(cx *Cx, _ Size) {
						sizeThemes = append(sizeThemes, cx.Theme())
					})
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200})
		defer h.Close()
		noErrors(t, h)

		sizeThemes = nil
		update(h, v, func() { boxW = 200 })
		noErrors(t, h)
		if len(sizeThemes) == 0 {
			t.Fatal("OnSizeChange did not fire on width change")
		}
		for i, th := range sizeThemes {
			if th == nil || th.Background != dark.Background {
				t.Fatalf("OnSizeChange[%d] cx.Theme() Background = %+v, want dark %+v", i, th, dark.Background)
			}
		}
	})

	// 7. In-place mutation of caller *Theme followed by hover repaint before view rebuild
	//    must pass verifyIncremental without reading mutated caller fields.
	t.Run("inplace_mutation_hover_repaint_verify_incremental", func(t *testing.T) {
		mut := DarkTheme()
		origHover := mut.SurfaceHover
		v := newView(func(*Cx) Element {
			return Div().ID("win").Child(
				WithTheme(mut, func(*Cx) Element {
					return Div().ID("card").Padding(10).Child(Button("hbtn", "Hover"))
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		mut.Accent = RGB(0xaa5500)
		mut.SurfaceHover = RGB(0x334455)
		rendersBefore := h.Renders()
		bb := windowBoundsOf(h, "win/card/hbtn")
		h.MoveAt(bb.X+bb.Width/2, bb.Y+bb.Height/2)
		h.Advance(200 * time.Millisecond)
		noErrors(t, h)
		if h.Renders() != rendersBefore {
			t.Fatalf("hover repaint unexpectedly rebuilt: renders %d -> %d", rendersBefore, h.Renders())
		}
		h.do(func() {
			btn := h.w.presented.byID.get("win/card/hbtn")
			if got := h.w.presented.effectiveStyle(btn).bg; got != origHover {
				t.Fatalf("repaint before re-eval Bg = %+v, want original snapshot hover %+v", got, origHover)
			}
		})

		h.do(func() { h.w.invalidate(v) })
		noErrors(t, h)
		h.Advance(200 * time.Millisecond)
		noErrors(t, h)
		h.do(func() {
			btn := h.w.presented.byID.get("win/card/hbtn")
			if got := h.w.presented.effectiveStyle(btn).bg; got != RGB(0x334455) {
				t.Fatalf("after rebuild + settle Bg = %+v, want updated hover %+v", got, RGB(0x334455))
			}
		})
	})

	// 8. WithTheme(nil, ...) wrapping Button / ToolbarItem inside Toolbar supports dynamic overflow projection.
	t.Run("toolbar_nil_theme_dynamic_overflow", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Width(130).Child(
				Toolbar("tb").Label("Tools").Child(
					WithTheme(nil, func(*Cx) Element {
						return Button("b1", "AlphaLongLabel")
					}),
					ToolbarItem(WithTheme(nil, func(*Cx) Element {
						return Button("b2", "BetaLongLabel")
					})).Priority(ToolbarPriorityDefault),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		more := presentedNode(h, "root/tb/overflow")
		if more == nil || more.isHidden() {
			t.Fatalf("expected Toolbar overflow button when WithTheme(nil) items overflow")
		}
		if err := h.Click("root/tb/overflow"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if presentedNode(h, "root/tb/overflow/menu") == nil {
			t.Fatal("expected Toolbar overflow menu to open for WithTheme(nil) items")
		}
	})
}

func TestWithThemeR2Regressions(t *testing.T) {
	dark := *DarkTheme()

	// 1. Dark Popover opened inside dark WithTheme inside Light root window must retain
	//    dark themeScopes boundary (not fall back to LightTheme on layer root / TextField placeholder).
	t.Run("light_win_dark_scope_opens_dark_popover_with_textfield_placeholder", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("win").Child(
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("dark-card").Child(
						Button("anchor", "Open"),
						Popover("dpop").Label("Dark Popover").Content(
							Div().ID("pop-body").Column().Gap(6).Child(
								Text("Hint").ID("pop-txt"),
								TextField("ptf", "").Placeholder("Type..."),
							),
						),
					)
				}),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		h.do(func() {
			f := h.w.presented
			pop := f.byID.get("win/dark-card/dpop")
			ptf := f.byID.get("win/dark-card/dpop/pop-body/ptf")
			txt := f.byID.get("win/dark-card/dpop/pop-body/pop-txt")
			if pop == nil || ptf == nil || txt == nil {
				t.Fatalf("missing popover nodes: pop=%v ptf=%v txt=%v", pop, ptf, txt)
			}
			if th := f.themeScopes[pop.nodeBuild]; th == nil || th.Background != dark.Background {
				t.Fatalf("dark Popover root missing themeScopes entry: got %+v", th)
			}
			if got := f.effectiveTheme(ptf, f.rootTheme); got.TextMuted != dark.TextMuted || got.Surface != dark.Surface {
				t.Fatalf("TextField inside dark Popover effectiveTheme = %+v, want dark", got)
			}
			if pop.style.bg != dark.Surface {
				t.Fatalf("dark Popover Bg = %+v, want dark.Surface %+v", pop.style.bg, dark.Surface)
			}
			if txt.ts.color != dark.Text {
				t.Fatalf("Text inside dark Popover color = %+v, want dark.Text %+v", txt.ts.color, dark.Text)
			}
		})
	})

	// 2. Toolbar overflow menu open inside dark WithTheme keeps dark theme across sibling updates
	//    taking the slot < 0 keepView/rebuildPath reuse path.
	t.Run("dark_toolbar_overflow_menu_reuse_slot_negative_stays_dark", func(t *testing.T) {
		tbView := newView(func(*Cx) Element {
			return Div().ID("tb-box").Width(120).Child(
				Toolbar("tb").Label("Tools").Child(
					Button("b1", "AlphaLongAction"),
					Button("b2", "BetaLongAction"),
				),
			)
		})
		sibTick := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(&dark, func(*Cx) Element { return Embed(tbView) }),
				Div().ID("sib").Child(Text(fmt.Sprintf("%d", sibTick))),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		if err := h.Click("root/tb-box/tb/overflow"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)
		if presentedNode(h, "root/tb-box/tb/overflow/menu").style.bg != dark.Surface {
			t.Fatalf("initial dark toolbar overflow menu Bg = %+v, want dark.Surface", presentedNode(h, "root/tb-box/tb/overflow/menu").style.bg)
		}

		// When overflow menu is open, wireToolbarOverflowTrigger disables view reuse (noViewReuse),
		// so sibling updates rebuild tbView via slot >= 0; confirm dl.theme/dl.ctx remain dark.
		update(h, root, func() { sibTick = 1 })
		noErrors(t, h)
		menu := presentedNode(h, "root/tb-box/tb/overflow/menu")
		if menu == nil {
			t.Fatal("dark toolbar overflow menu disappeared on sibling update")
		}
		if menu.style.bg != dark.Surface {
			t.Fatalf("reused (slot < 0) toolbar overflow menu Bg = %+v, want dark.Surface %+v", menu.style.bg, dark.Surface)
		}
		h.do(func() {
			if got := h.w.presented.effectiveTheme(menu, h.w.presented.rootTheme); got.Background != dark.Background {
				t.Fatalf("reused (slot < 0) toolbar overflow menu effectiveTheme = %+v, want dark", got)
			}
		})
	})

	// 3. New child with OnSizeChange under a host whose dark WithTheme was removed in candidate
	//    must not walk candidate parent chain into committed dark host and instead reads root theme.
	t.Run("unthemed_new_size_observer_after_dark_scope_removed_gets_root_theme", func(t *testing.T) {
		light := LightTheme()
		useDark := true
		addSized := false
		var obsTheme *Theme
		var v View
		v = newView(func(*Cx) Element {
			host := Div().ID("host").Width(160).Column().Child(Text("base"))
			if addSized {
				host.Child(Div().ID("sized").Width(80).Height(20).OnSizeChange(func(cx *Cx, _ Size) {
					obsTheme = cx.Theme()
				}))
			}
			if useDark {
				return Div().ID("win").Child(WithTheme(&dark, func(*Cx) Element { return host }))
			}
			return Div().ID("win").Child(host)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200})
		defer h.Close()
		noErrors(t, h)

		obsTheme = nil
		update(h, v, func() {
			useDark = false
			addSized = true
		})
		noErrors(t, h)
		if obsTheme == nil || obsTheme.Background != light.Background {
			t.Fatalf("pre-commit OnSizeChange on newly unthemed child got Background %+v, want light %+v", obsTheme, light.Background)
		}
	})

	// 4. Mixed frame allocating new theme C while outer callback reused custom snapshot A (shadowed by inner B)
	//    must retain A in themePool so subsequent frames reuse A with zero allocations and zero false invalidations.
	t.Run("mixed_new_and_reused_theme_pool_retains_outer_snapshot", func(t *testing.T) {
		customA := *DarkTheme()
		customA.Accent = RGB(0x11aa44)
		customB := *DarkTheme()
		customB.Accent = RGB(0xaa2244)
		customC := *DarkTheme()
		customC.Accent = RGB(0x4466ff)

		mode := 0
		var snapA1, snapA2, snapA3 *Theme
		v := newView(func(*Cx) Element {
			aCopy := customA
			switch mode {
			case 0:
				return Div().ID("root").Child(
					WithTheme(&aCopy, func(oc *Cx) Element {
						snapA1 = oc.Theme()
						return Div().ID("box").Background(oc.Theme().Accent)
					}),
				)
			case 1:
				bCopy := customB
				cCopy := customC
				return Div().ID("root").Column().Child(
					WithTheme(&aCopy, func(oc *Cx) Element {
						snapA2 = oc.Theme()
						return WithTheme(&bCopy, func(ic *Cx) Element {
							return Div().ID("box").Background(ic.Theme().Accent)
						})
					}),
					WithTheme(&cCopy, func(cc *Cx) Element {
						return Div().ID("sib").Background(cc.Theme().Accent)
					}),
				)
			default:
				return Div().ID("root").Child(
					WithTheme(&aCopy, func(oc *Cx) Element {
						snapA3 = oc.Theme()
						return Div().ID("box").Background(oc.Theme().Accent)
					}),
				)
			}
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		if snapA1 == nil {
			t.Fatal("initial snapA1 is nil")
		}

		update(h, v, func() { mode = 1 })
		noErrors(t, h)
		if snapA2 != snapA1 {
			t.Fatalf("outer callback in mode 1 did not reuse A: %p != %p", snapA2, snapA1)
		}

		update(h, v, func() { mode = 2 })
		noErrors(t, h)
		if snapA3 != snapA1 {
			t.Fatalf("reused snapshot A was dropped during mixed allocation frame: %p != %p", snapA3, snapA1)
		}
	})
}

func TestWithThemeR3Regressions(t *testing.T) {
	dark := *DarkTheme()

	// 1. P1-1: Exited dynamic theme snapshots B_1 -> B_2 -> B_3 -> none must be reclaimed
	//    immediately from f.themePool while retained A stays pooled across frames; also test 64/65 cap.
	t.Run("pool_evicts_exited_snapshots_and_64_65_cap", func(t *testing.T) {
		customA := *DarkTheme()
		customA.Accent = RGB(0x11aa44)
		makeB := func(hex uint32) Theme {
			th := *DarkTheme()
			th.Accent = RGB(hex)
			return th
		}
		b1 := makeB(0xaa1111)
		b2 := makeB(0xaa2222)
		b3 := makeB(0xaa3333)

		var curB *Theme = &b1
		var snapA, snapB1, snapB2, snapB3 *Theme
		var keptCount int
		keptChild := newView(func(cx *Cx) Element {
			keptCount++
			return Div().ID("kept").Background(cx.Theme().Accent).Child(Text("k"))
		})
		v := newView(func(*Cx) Element {
			aCopy := customA
			kids := []Element{
				WithTheme(&aCopy, func(oc *Cx) Element {
					snapA = oc.Theme()
					return Embed(keptChild)
				}),
			}
			if curB != nil {
				bCopy := *curB
				kids = append(kids, WithTheme(&bCopy, func(bc *Cx) Element {
					switch curB {
					case &b1:
						snapB1 = bc.Theme()
					case &b2:
						snapB2 = bc.Theme()
					case &b3:
						snapB3 = bc.Theme()
					}
					return Div().ID("dyn").Background(bc.Theme().Accent).Child(Text("d"))
				}))
			}
			return Div().ID("root").Column().Child(kids...)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		firstA := snapA
		firstB1 := snapB1
		if firstA == nil || firstB1 == nil {
			t.Fatalf("expected non-nil initial snapshots A=%p B1=%p", firstA, firstB1)
		}

		update(h, v, func() { curB = &b2 })
		noErrors(t, h)
		h.do(func() {
			pool := h.w.presented.themePool
			if !slices.Contains(pool, firstA) || !slices.Contains(pool, snapB2) {
				t.Fatalf("themePool missing A or B2: %v", pool)
			}
			if slices.Contains(pool, firstB1) || len(pool) != 2 {
				t.Fatalf("themePool leaked exited B1: len=%d pool=%v", len(pool), pool)
			}
		})

		update(h, v, func() { curB = &b3 })
		noErrors(t, h)
		h.do(func() {
			pool := h.w.presented.themePool
			if !slices.Contains(pool, firstA) || !slices.Contains(pool, snapB3) {
				t.Fatalf("themePool missing A or B3: %v", pool)
			}
			if slices.Contains(pool, firstB1) || slices.Contains(pool, snapB2) || len(pool) != 2 {
				t.Fatalf("themePool leaked exited B1/B2: len=%d pool=%v", len(pool), pool)
			}
		})

		// Removing B altogether while A stays must shrink themePool down to [A].
		update(h, v, func() { curB = nil })
		noErrors(t, h)
		h.do(func() {
			pool := h.w.presented.themePool
			if len(pool) != 1 || pool[0] != firstA {
				t.Fatalf("themePool did not shrink to [A] when B exited: len=%d pool=%v", len(pool), pool)
			}
			if snapA != firstA {
				t.Fatalf("snapshot A changed across shrink: %p -> %p", firstA, snapA)
			}
		})

		// Verify steady-state finalizeThemePool with kept custom scope via themeScopes performs 0 allocations.
		h.do(func() {
			cand := &frame{
				rootTheme:   h.w.presented.rootTheme,
				work:        true,
				themeScopes: map[*nodeBuild]*Theme{h.w.presented.byID.get("root/kept").nodeBuild: firstA},
			}
			b := &builder{w: h.w, f: cand}
			if allocs := testing.AllocsPerRun(50, func() {
				b.themePool = nil
				b.presentedThemeMask = 0
				cand.themePool = nil
				b.finalizeThemePool()
				if len(cand.themePool) != 1 || cand.themePool[0] != firstA {
					t.Fatalf("finalizeThemePool lost kept custom scope A: %v", cand.themePool)
				}
			}); allocs != 0 {
				t.Fatalf("steady-state finalizeThemePool with kept themeScopes allocated %v times, want 0", allocs)
			}
		})

		// Boundary test for presentedThemeMask 64-bit cap vs >=65 slow path.
		count := 64
		customMany := make([]Theme, 66)
		for i := range customMany {
			customMany[i] = *DarkTheme()
			customMany[i].Accent = RGB(uint32(0x100001 + i*17))
		}
		manyView := newView(func(*Cx) Element {
			children := make([]Element, 0, count)
			for i := 0; i < count; i++ {
				thCopy := customMany[i]
				children = append(children, WithTheme(&thCopy, func(sc *Cx) Element {
					return Div().ID(fmt.Sprintf("m%d", i)).Background(sc.Theme().Accent)
				}))
			}
			return Div().ID("many").Column().Child(children...)
		})
		hm := NewHeadless(manyView, HeadlessOptions{Width: 320, Height: 600})
		defer hm.Close()
		noErrors(t, hm)
		var snaps64 []*Theme
		hm.do(func() {
			snaps64 = slices.Clone(hm.w.presented.themePool)
			if len(snaps64) != 64 {
				t.Fatalf("64-scope themePool len = %d, want 64", len(snaps64))
			}
		})
		// Cap (64) steady reuse without rebuilding new snapshots.
		update(hm, manyView, func() {})
		noErrors(t, hm)
		hm.do(func() {
			if len(hm.w.presented.themePool) != 64 || hm.w.presented.themePool[63] != snaps64[63] {
				t.Fatalf("64-scope steady reuse failed: len=%d", len(hm.w.presented.themePool))
			}
		})
		// Cap+1 (65): hits i >= 64 slow path on subsequent steady frame.
		update(hm, manyView, func() { count = 65 })
		noErrors(t, hm)
		hm.do(func() {
			if len(hm.w.presented.themePool) != 65 {
				t.Fatalf("65-scope themePool len = %d, want 65", len(hm.w.presented.themePool))
			}
		})
		var ptr64Before *Theme
		hm.do(func() { ptr64Before = hm.w.presented.themeScopes[hm.w.presented.byID.get("many/m64").nodeBuild] })
		update(hm, manyView, func() {})
		noErrors(t, hm)
		hm.do(func() {
			if len(hm.w.presented.themePool) != 65 {
				t.Fatalf("65-scope steady reuse dropped pool entry: len=%d", len(hm.w.presented.themePool))
			}
			if got := hm.w.presented.themeScopes[hm.w.presented.byID.get("many/m64").nodeBuild]; got != ptr64Before {
				t.Fatalf("65th scope snapshot not reused across steady frame: %p -> %p", ptr64Before, got)
			}
		})
		// Shrinking back 65 -> 64 drops the 65th exited snapshot.
		update(hm, manyView, func() { count = 64 })
		noErrors(t, hm)
		hm.do(func() {
			if len(hm.w.presented.themePool) != 64 || slices.Contains(hm.w.presented.themePool, ptr64Before) {
				t.Fatalf("65th exited snapshot leaked after shrink to 64: len=%d", len(hm.w.presented.themePool))
			}
		})
	})

	// 2. P1-2: DragEnd dispatched during commit(f) transition window (w.presented = f while f.work == true)
	//    on a removed node old := prev.byID.get(id) must not walk old.up.alt into rebuilt host's new theme.
	t.Run("drag_end_during_commit_transition_never_reads_rebuilt_host_theme", func(t *testing.T) {
		light := LightTheme()
		third := *DarkTheme()
		third.Background = RGB(0x092418)
		third.Accent = RGB(0x22ee88)

		useThird := false
		showChild := true
		var dragPhases []DragPhase
		var dragThemes []*Theme

		v := newView(func(*Cx) Element {
			host := Div().ID("host").Width(240).Height(180).Column()
			if showChild {
				host.Child(
					Div().ID("drag-child").Width(160).Height(80).Background(RGB(0x334455)).
						OnDrag(func(cx *Cx, ev DragEvent) {
							dragPhases = append(dragPhases, ev.Phase)
							dragThemes = append(dragThemes, cx.Theme())
						}),
				)
			}
			scopeTh := &dark
			if useThird {
				scopeTh = &third
			}
			return Div().ID("root").Width(320).Height(220).Child(
				WithTheme(scopeTh, func(*Cx) Element { return host }),
			)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220})
		defer h.Close()
		noErrors(t, h)

		// Press and move to engage w.capture on "root/host/drag-child" inside dark host.
		h.PressAt(60, 40)
		h.MoveAt(80, 50)
		noErrors(t, h)
		if len(dragPhases) == 0 || dragPhases[0] != DragStart || dragThemes[0].Background != dark.Background {
			t.Fatalf("expected DragStart under dark theme, got phases=%v themes=%v", dragPhases, dragThemes)
		}

		// Remove dragged child AND switch same-ID host to third theme in one frame.
		update(h, v, func() {
			showChild = false
			useThird = true
		})
		noErrors(t, h)

		var endTheme *Theme
		for i, ph := range dragPhases {
			if ph == DragEnd {
				endTheme = dragThemes[i]
				break
			}
		}
		if endTheme == nil {
			t.Fatalf("expected DragEnd on removed captured child, got phases=%v", dragPhases)
		}
		if endTheme.Accent == third.Accent || endTheme.Background == third.Background {
			t.Fatalf("unmounted DragEnd leaked rebuilt host's third theme: %+v", endTheme)
		}
		if endTheme.Background != light.Background {
			t.Fatalf("unmounted DragEnd theme Background = %+v, want root light %+v", endTheme.Background, light.Background)
		}

		// Also verify hasNode directly during f.work == true for kept/rebuilt/layer/removed nodes.
		h.do(func() {
			p := h.w.presented
			host := p.byID.get("root/host")
			p.work = true
			defer func() { p.work = false }()
			if !p.hasNode(host) {
				t.Fatal("hasNode(host) returned false for live node during f.work=true")
			}
			stale := &node{nodeBuild: &nodeBuild{}, up: host.slot}
			if p.hasNode(stale) {
				t.Fatal("hasNode(stale) returned true for node absent from host.children")
			}
			layerNode := &node{nodeBuild: &nodeBuild{layer: &AnchoredElement{}}, up: host.slot}
			if p.hasNode(layerNode) {
				t.Fatal("hasNode(layerNode) returned true for unmounted layer root")
			}
			if cx := h.w.targetContext(v, stale); cx.Theme().Background != light.Background {
				t.Fatalf("targetContext(anonymous stale during f.work=true) = %+v, want light", cx.Theme())
			}
		})
	})

	// 3. P2-1 & P2-2: enqueueOpenToolbarOverflowLayers without placeholder (slot < 0) captures
	//    dark layer theme & buildContext without touching outer b.th/b.ctx; slot >= 0 reuses placeholder ctx.
	t.Run("toolbar_overflow_slot_negative_without_placeholder_captures_dark_theme_and_ctx", func(t *testing.T) {
		light := LightTheme()
		var tbMeta *toolbarMeta
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				WithTheme(&dark, func(*Cx) Element {
					return Div().ID("tb-box").Width(160).Child(
						Toolbar("tb").Label("Tools").Child(
							Button("b1", "AlphaLongAction"),
							Button("b2", "BetaLongAction"),
						),
					)
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260})
		defer h.Close()
		noErrors(t, h)
		if err := h.Click("root/tb-box/tb/overflow"); err != nil {
			t.Fatal(err)
		}
		noErrors(t, h)

		var errMsg string
		h.do(func() {
			f := h.w.presented
			c := h.w.views[root].build
			if len(c.toolbars) == 0 {
				errMsg = "expected toolbarMeta on root view cache"
				return
			}
			tbMeta = c.toolbars[0]
			tbNode := f.byID.get("root/tb-box/tb")
			moreNode := f.byID.get("root/tb-box/tb/overflow")
			if tbNode == nil || moreNode == nil {
				errMsg = "missing toolbar or overflow node"
				return
			}
			ms := h.w.states[moreNode.id].menu
			if ms == nil || !ms.open {
				errMsg = "overflow menu state not open"
				return
			}

			// Probe slot < 0 path directly with NO placeholder queued in b.layers.
			lightSnap := bRootLightSnap()
			cand := &frame{
				root:        f.root,
				rootTheme:   lightSnap,
				themeScopes: maps.Clone(f.themeScopes),
				byID:        f.byID,
				work:        false,
			}
			outerCtx := h.w.buildContextSet().root
			b := &builder{
				w:        h.w,
				tree:     h.w.tree,
				f:        cand,
				ids:      map[string]*node{},
				th:       lightSnap,
				ctx:      outerCtx,
				toolbars: []builtToolbar{{meta: tbMeta, tbNode: tbNode, openMS: ms}},
				layers:   nil, // guarantees slot == -1!
			}
			b.enqueueOpenToolbarOverflowLayers(0, 0)
			if len(b.layers) != 1 {
				errMsg = fmt.Sprintf("expected 1 layer queued on slot < 0, got %d", len(b.layers))
				return
			}
			dl := b.layers[0]
			if dl.theme == nil || dl.theme.Background != dark.Background {
				errMsg = fmt.Sprintf("slot < 0 dl.theme = %+v, want dark %+v", dl.theme, dark)
				return
			}
			if dl.ctx.themeContext() == nil || dl.ctx.themeContext().Background != dark.Background {
				errMsg = fmt.Sprintf("slot < 0 dl.ctx.themeContext() = %+v, want dark %+v", dl.ctx.themeContext(), dark)
				return
			}
			if b.th != lightSnap || b.ctx != outerCtx {
				errMsg = "enqueueOpenToolbarOverflowLayers leaked builder th/ctx after slot < 0"
				return
			}

			// Probe slot >= 0 branch preserves placeholder ctx pointer directly (no redundant b.withTheme copy).
			phCtx := &buildContext{theme: &dark}
			b2 := &builder{
				w:        h.w,
				tree:     h.w.tree,
				f:        cand,
				ids:      map[string]*node{},
				th:       lightSnap,
				ctx:      outerCtx,
				toolbars: []builtToolbar{{meta: tbMeta, tbNode: tbNode, openMS: ms}},
				layers:   []deferredLayer{{anchor: moreNode, ctx: phCtx, theme: &dark}},
			}
			b2.enqueueOpenToolbarOverflowLayers(0, 0)
			if len(b2.layers) != 1 || b2.layers[0].ctx != phCtx || b2.layers[0].theme != &dark {
				errMsg = "slot >= 0 did not preserve existing placeholder ctx/theme directly"
				return
			}
			_ = light
		})
		if errMsg != "" {
			t.Fatal(errMsg)
		}
	})
}

func TestWithThemeR4Regressions(t *testing.T) {
	dark := *DarkTheme()

	// 1. P1-1: Same-ID / same-slot disabled replacement during drag must not let targetContext
	//    swap unmounted old node to the new disabled node's theme during DragEnd.
	t.Run("drag_end_disabled_same_id_keeps_old_theme", func(t *testing.T) {
		third := *DarkTheme()
		third.Background = RGB(0x0a2b1c)
		third.Accent = RGB(0x22dd88)

		disabled := false
		var dragPhases []DragPhase
		var dragThemes []*Theme

		v := newView(func(*Cx) Element {
			child := Div().ID("drag-child").Width(180).Height(80).Background(RGB(0x334455)).
				OnDrag(func(cx *Cx, ev DragEvent) {
					dragPhases = append(dragPhases, ev.Phase)
					dragThemes = append(dragThemes, cx.Theme())
				})
			if disabled {
				child.Disabled(true)
				return Div().ID("root").Width(320).Height(220).Child(
					WithTheme(&third, func(*Cx) Element { return child }),
				)
			}
			return Div().ID("root").Width(320).Height(220).Child(child)
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(&dark) })
		noErrors(t, h)

		var oldDragNode *node
		h.do(func() { oldDragNode = h.w.presented.byID.get("root/drag-child") })
		h.PressAt(60, 40)
		h.MoveAt(80, 50)
		noErrors(t, h)
		if len(dragPhases) == 0 || dragPhases[0] != DragStart || dragThemes[0].Background != dark.Background {
			t.Fatalf("expected DragStart under dark root theme, got phases=%v themes=%v", dragPhases, dragThemes)
		}

		// Replace same ID with disabled child under third theme: DragEnd must keep dark, not third.
		update(h, v, func() { disabled = true })
		noErrors(t, h)

		var endTheme *Theme
		for i, ph := range dragPhases {
			if ph == DragEnd {
				endTheme = dragThemes[i]
				break
			}
		}
		if endTheme == nil {
			t.Fatalf("expected DragEnd on disabled same-ID replacement, got phases=%v", dragPhases)
		}
		if endTheme.Accent == third.Accent || endTheme.Background == third.Background {
			t.Fatalf("DragEnd leaked replacement disabled node's third theme: %+v", endTheme)
		}
		if endTheme.Background != dark.Background {
			t.Fatalf("DragEnd theme Background = %+v, want old dark %+v", endTheme.Background, dark.Background)
		}

		// Also verify targetContext distinguishes old slotted node (rejected) vs slotless synthetic node (byID fallback).
		h.do(func() {
			if oldDragNode == nil || oldDragNode.slot == nil {
				t.Fatal("missing oldDragNode slot")
			}
			if got := h.w.targetContext(v, oldDragNode).Theme(); got.Background != dark.Background {
				t.Fatalf("targetContext(replaced oldDragNode) = %+v, want dark root", got)
			}
			synthetic := &node{nodeBuild: &nodeBuild{id: "root/drag-child"}}
			if got := h.w.targetContext(v, synthetic).Theme(); got.Accent != third.Accent {
				t.Fatalf("targetContext(slotless synthetic) = %+v, want third %+v", got, third)
			}
		})
	})

	// 2. P1-2: Custom rootTheme R + pool [A] -> Light root + local WithTheme(R) (even shadowed by A)
	//    must register R in b.themePool so Frame 3 reuses R with zero new Theme allocations.
	t.Run("presented_root_theme_promoted_to_local_scope_retained_in_pool", func(t *testing.T) {
		customR := *DarkTheme()
		customR.Background = RGB(0x161822)
		customR.Accent = RGB(0x66aaff)
		customA := *DarkTheme()
		customA.Accent = RGB(0xee6699)

		mode := 0
		var snapRFrame1, snapRFrame2, snapRFrame3 *Theme

		v := newView(func(cx *Cx) Element {
			aCopy := customA
			switch mode {
			case 0:
				snapRFrame1 = cx.Theme()
				return Div().ID("root").Child(
					WithTheme(&aCopy, func(ac *Cx) Element {
						return Div().ID("box").Background(ac.Theme().Accent)
					}),
				)
			case 1:
				rCopy := customR
				// Outer WithTheme(&rCopy) is shadowed on the same root by inner WithTheme(&aCopy),
				// so R is absent from themeScopes while A keeps presented pool [A] fully live.
				return Div().ID("root").Child(
					WithTheme(&rCopy, func(rc *Cx) Element {
						snapRFrame2 = rc.Theme()
						return WithTheme(&aCopy, func(ac *Cx) Element {
							return Div().ID("box").Background(ac.Theme().Accent)
						})
					}),
				)
			default:
				rCopy := customR
				return Div().ID("root").Child(
					WithTheme(&rCopy, func(rc *Cx) Element {
						snapRFrame3 = rc.Theme()
						return Div().ID("box").Background(rc.Theme().Accent)
					}),
				)
			}
		})

		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(&customR) })
		noErrors(t, h)
		if snapRFrame1 == nil || snapRFrame1.Background != customR.Background {
			t.Fatalf("frame 1 root theme = %+v, want customR", snapRFrame1)
		}

		// Frame 2: switch root to Light and promote previous rootTheme R to local WithTheme(&rCopy).
		light := LightTheme()
		h.Run(func(a *App) {
			mode = 1
			a.SetTheme(light)
		})
		noErrors(t, h)
		if snapRFrame2 != snapRFrame1 {
			t.Fatalf("frame 2 did not reuse presented.rootTheme R: %p != %p", snapRFrame2, snapRFrame1)
		}
		h.do(func() {
			if !slices.Contains(h.w.presented.themePool, snapRFrame1) {
				t.Fatalf("promoted rootTheme R missing from frame 2 themePool: %v", h.w.presented.themePool)
			}
		})

		// Frame 3: R stays in pool with zero new Theme snapshot allocations.
		update(h, v, func() { mode = 2 })
		noErrors(t, h)
		if snapRFrame3 != snapRFrame1 {
			t.Fatalf("frame 3 reallocated promoted theme R: %p != %p", snapRFrame3, snapRFrame1)
		}
		h.do(func() {
			cand := &frame{rootTheme: h.w.presented.rootTheme, work: true}
			b := &builder{w: h.w, f: cand}
			rFresh := customR
			if allocs := testing.AllocsPerRun(50, func() {
				b.themePool = nil
				b.presentedThemeMask = 0
				if got := b.resolveScopedTheme(&rFresh); got != snapRFrame1 {
					t.Fatalf("steady resolveScopedTheme(R) = %p, want %p", got, snapRFrame1)
				}
			}); allocs != 0 {
				t.Fatalf("steady resolveScopedTheme(promoted R) allocated %v times, want 0", allocs)
			}
		})
	})
}

func bRootLightSnap() *Theme { return &lightThemeSnap }
