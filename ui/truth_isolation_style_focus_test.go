package ui

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

var truthIsolationVerifyModes = [...]struct {
	name   string
	verify bool
}{
	{"verify=false", false},
	{"verify=true", true},
}

func testStaticRGBImage() *ImageData {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			img.SetNRGBA(x, y, color.NRGBA{R: 0x33, G: 0x66, B: 0x99, A: 0xff})
		}
	}
	return NewImage(img)
}

func assertActiveStyleWatchInvariants(t *testing.T, w *windowRuntime) {
	t.Helper()
	for i, st := range w.activeStyleWatches {
		if st == nil || st.styleWatch == nil || st.styleWatch.nb == nil {
			t.Errorf("activeStyleWatches[%d] has invalid watch: %+v", i, st)
			continue
		}
		if st.styleWatch.activeIdx != int32(i) {
			t.Errorf("activeStyleWatches[%d] (%q) activeIdx = %d, want %d",
				i, st.styleWatch.nb.id, st.styleWatch.activeIdx, i)
		}
		if w.states[st.styleWatch.nb.id] != st {
			t.Errorf("activeStyleWatches[%d] (%q) detached from w.states", i, st.styleWatch.nb.id)
		}
	}
}

func hasActiveStyleWatch(w *windowRuntime, id string) bool {
	for i, st := range w.activeStyleWatches {
		if st != nil && st.styleWatch != nil && st.styleWatch.nb != nil &&
			st.styleWatch.activeIdx == int32(i) && st.styleWatch.nb.id == id && w.states[id] == st {
			return true
		}
	}
	return false
}

func TestTruthIsolationSparseStyleWatch(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(styleWatch{}) > 32 {
		t.Fatalf("unsafe.Sizeof(styleWatch{}) = %d, want <= 32", unsafe.Sizeof(styleWatch{}))
	}
	base, hov, foc, act := RGB(0x202020), RGB(0x336699), RGB(0x228844), RGB(0x993355)
	staticImg := testStaticRGBImage()

	t.Run("FailedCandidateAddedFocusStyleNoDirtyLeak", func(t *testing.T) {
		kinds := []struct {
			name       string
			canRepaint bool
			build      func() Element
		}{
			{"staticDiv", true, func() Element { return Div().ID("target").Size(40).Focusable().Background(base) }},
			{"staticImage", true, func() Element { return Image(staticImg).ID("target").Width(40).Height(40) }},
			{"staticIcon", true, func() Element { return Icon(IconCheck).ID("target").FontSize(16) }},
			{"staticWebView", false, func() Element { return WebView("target").Width(40).Height(40).Background(base) }},
		}
		for _, tc := range kinds {
			t.Run(tc.name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
						if !verify {
							// Keep the verify=false subtest isolated from an inherited
							// AMBI_VERIFY_INCREMENTAL=1 environment so the repaint-path
							// assertion exercises the preserved Frame 0 tree rather than
							// replaying the mutated candidate closure in the oracle.
							t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
						}
						addFocusStyle := false
						failNextPass := false
						var sizerW float32 = 40
						firedInterPassFocus := false

						targetView := newView(func(cx *Cx) Element {
							if !addFocusStyle {
								return tc.build()
							}
							return Div().ID("target").Size(40).Focusable().Background(base).
								FocusStyle(func(s *Style) { s.Background(foc) })
						})
						faultView := newView(func(cx *Cx) Element {
							if failNextPass && firedInterPassFocus {
								failNextPass = false
								panic("reject pass 1 after inter-pass focus")
							}
							return Div().ID("fault").Size(10)
						})
						sizerView := newView(func(cx *Cx) Element {
							return Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
								if sz.Width == 80 && addFocusStyle {
									firedInterPassFocus = true
									cx.Focus("root/target")
									cx.w.invalidate(faultView)
								}
							})
						})
						sibView := newView(func(cx *Cx) Element {
							return Div().ID("sib").Size(40).Background(base).
								HoverStyle(func(s *Style) { s.Background(hov) })
						})
						root := newView(func(cx *Cx) Element {
							return Div().ID("root").Column().Size(240).Child(
								Embed(sizerView),
								Embed(targetView),
								Embed(sibView),
								Embed(faultView),
							)
						})
						h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: verify})
						defer h.Close()
						noErrors(t, h)

						var (
							buildErr     error
							txNonNil     bool
							dirtyLen     int
							watchNonNil  bool
							activeNonNil bool
						)
						h.do(func() {
							addFocusStyle = true
							failNextPass = true
							sizerW = 80
							h.w.invalidate(targetView)
							h.w.invalidate(sizerView)
							_, buildErr = h.w.buildFrame()
							txNonNil = h.w.frameTx != nil
							dirtyLen = len(h.w.styleDirty)
							if st := h.w.states["root/target"]; st != nil && st.styleWatch != nil {
								watchNonNil = true
							}
							activeNonNil = hasActiveStyleWatch(h.w, "root/target")
							// Cancel the inter-pass retry and pending focus reveal so we can
							// isolate the styleDirty invariant on tryPaintFrame directly against
							// the preserved Frame 0 presented tree.
							h.w.needsFrame = false
							h.w.repaintBlocked = false
							h.w.focusAsked = ""
							h.w.revealFocus = false
							h.w.views[targetView].dirty = false
							h.w.views[sizerView].dirty = false
							h.w.views[faultView].dirty = false
						})
						if !firedInterPassFocus {
							t.Fatal("inter-pass OnSizeChange focus did not run")
						}
						if buildErr == nil || !strings.Contains(buildErr.Error(), "reject pass 1") {
							t.Fatalf("expected pass 1 failure error, got %v", buildErr)
						}
						if txNonNil {
							t.Fatal("w.frameTx leaked after failed build")
						}
						if dirtyLen != 0 {
							t.Fatalf("failed candidate polluted committed styleDirty: len=%d", dirtyLen)
						}
						if watchNonNil {
							t.Fatal("failed candidate installed committed styleWatch")
						}
						if activeNonNil {
							t.Fatal("failed candidate polluted activeStyleWatches")
						}

						if !verify && tc.canRepaint {
							if err := h.Hover("root/sib"); err != nil {
								t.Fatal(err)
							}
							var repainted bool
							h.do(func() {
								repainted = h.w.presented != nil && h.w.presented.repainted
								dirtyLen = len(h.w.styleDirty)
							})
							if !repainted {
								t.Fatal("expected sibling hover to take repaint path cleanly after failed candidate")
							}
							if dirtyLen != 0 {
								t.Fatalf("unexpected styleDirty after sibling hover: len=%d", dirtyLen)
							}
							expectBg(t, h, "root/sib", hov)
						} else if !verify {
							var genBefore uint64
							h.do(func() { genBefore = h.w.gen })
							if err := h.Hover("root/target"); err != nil {
								t.Fatal(err)
							}
							var genAfter uint64
							h.do(func() {
								genAfter = h.w.gen
								dirtyLen = len(h.w.styleDirty)
							})
							if genAfter != genBefore || dirtyLen != 0 {
								t.Fatalf("hovering static %s after failed candidate emitted frame/dirty: gen=%d->%d dirty=%d",
									tc.name, genBefore, genAfter, dirtyLen)
							}
						}
					})
				}
			})
		}
	})

	t.Run("CrossTypeReplacementClearsStyleWatch", func(t *testing.T) {
		replacements := []struct {
			name  string
			build func() Element
		}{
			{"WebView", func() Element { return WebView("target").Width(60).Height(30).Background(base) }},
			{"Image", func() Element { return Image(staticImg).ID("target").Width(60).Height(30) }},
			{"Icon", func() Element { return Icon(IconCheck).ID("target").FontSize(16) }},
			{"StaticDiv", func() Element { return Div().ID("target").Width(60).Height(30).Background(base) }},
			{"StaticNonSelectableText", func() Element { return Text("plain").ID("target").Width(60).Height(30) }},
		}
		for _, tc := range replacements {
			t.Run(tc.name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
						if !verify {
							t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
						}
						replaced := false
						v := newView(func(cx *Cx) Element {
							var child Element
							if replaced {
								child = tc.build()
							} else {
								child = Div().ID("target").Width(60).Height(30).Background(base).
									HoverStyle(func(s *Style) { s.Background(hov) })
							}
							return Div().ID("root").Size(200).Child(child)
						})
						h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: verify})
						defer h.Close()
						noErrors(t, h)

						h.do(func() {
							assertActiveStyleWatchInvariants(t, h.w)
							st := h.w.states["root/target"]
							if st == nil || st.styleWatch == nil || !hasActiveStyleWatch(h.w, "root/target") {
								t.Errorf("expected committed styleWatch before replacement: st=%+v active=%v", st, h.w.activeStyleWatches)
							}
						})

						update(h, v, func() { replaced = true })
						noErrors(t, h)

						var genBefore uint64
						h.do(func() {
							assertActiveStyleWatchInvariants(t, h.w)
							genBefore = h.w.gen
							if st := h.w.states["root/target"]; st != nil && st.styleWatch != nil {
								t.Errorf("replacement %s kept stale styleWatch: %+v", tc.name, st.styleWatch)
							}
							if hasActiveStyleWatch(h.w, "root/target") {
								t.Errorf("replacement %s kept activeStyleWatches entry", tc.name)
							}
						})

						if err := h.Hover("root/target"); err != nil {
							t.Fatal(err)
						}
						h.do(func() {
							if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
								t.Errorf("hovering replaced %s emitted frame/dirty: gen=%d->%d needsFrame=%v styleDirty=%v",
									tc.name, genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
							}
						})
					})
				}
			})
		}
	})

	t.Run("StaticMemoReuseClearsPass0CandidateWatch", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var sizerW float32 = 40
				addHover := false
				sawPass0Watch := false
				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && addHover {
							if tx := cx.w.frameTx; tx != nil {
								if nb, ok := tx.pendingStyleWatchOf("root/memo"); ok && nb != nil {
									sawPass0Watch = true
								}
							}
							addHover = false
							cx.Notify()
						}
					})
					box := Div().ID("memo").Size(50).Background(base)
					if addHover {
						box.HoverStyle(func(s *Style) { s.Background(hov) })
					}
					return Div().ID("root").Column().Size(200).Child(sizer, box)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 180, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.do(func() {
					if n := h.w.presentedNode("root/memo"); n == nil || n.memo == nil {
						t.Errorf("expected initial memo node on root/memo, got %+v", n)
					}
				})

				update(h, root, func() {
					sizerW = 80
					addHover = true
				})
				noErrors(t, h)
				if !sawPass0Watch {
					t.Fatal("expected pass 0 candidate pendingStyleWatch on root/memo")
				}

				var genBefore uint64
				h.do(func() {
					genBefore = h.w.gen
					if st := h.w.states["root/memo"]; st != nil && st.styleWatch != nil {
						t.Errorf("reused static memo retained styleWatch: %+v", st.styleWatch)
					}
					if hasActiveStyleWatch(h.w, "root/memo") {
						t.Error("reused static memo retained activeStyleWatches entry")
					}
				})
				if err := h.Hover("root/memo"); err != nil {
					t.Fatal(err)
				}
				h.do(func() {
					if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
						t.Errorf("hovering reused static memo emitted frame/dirty: gen=%d->%d needsFrame=%v styleDirty=%v",
							genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
					}
				})
			})
		}
	})

	t.Run("MultiPassStaticThenRestoreWatchPreservesWinningWatch", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var sizerW float32 = 40
				hasHover := true
				sawNilSentinel := false

				boxView := newView(func(cx *Cx) Element {
					d := Div().ID("box").Size(50).Background(base)
					if hasHover {
						d.HoverStyle(func(s *Style) { s.Background(hov) })
					}
					return d
				})
				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !hasHover {
							if tx := cx.w.frameTx; tx != nil {
								nb, ok := tx.pendingStyleWatchOf("root/box")
								if ok && nb == nil {
									sawNilSentinel = true
								}
							}
							hasHover = true
							cx.w.invalidate(boxView)
						}
					})
					return Div().ID("root").Column().Size(200).Child(sizer, Embed(boxView))
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 180, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.do(func() {
					sizerW = 80
					hasHover = false
					h.w.invalidate(root)
					h.w.invalidate(boxView)
				})
				noErrors(t, h)
				if !sawNilSentinel {
					t.Fatal("expected pass 0 static replacement to record nil sentinel in pendingStyleWatch")
				}
				h.do(func() {
					n := h.w.presentedNode("root/box")
					st := h.w.states["root/box"]
					if n == nil || st == nil || st.styleWatch == nil || st.styleWatch.nb != n.nodeBuild {
						t.Errorf("winning watch not reconciled to winning nodeBuild: n=%+v st=%+v", n, st)
					}
					if !hasActiveStyleWatch(h.w, "root/box") {
						t.Error("activeStyleWatches missing restored watch")
					}
					assertActiveStyleWatchInvariants(t, h.w)
				})
				if err := h.Hover("root/box"); err != nil {
					t.Fatal(err)
				}
				expectBg(t, h, "root/box", hov)
				noErrors(t, h)
			})
		}
	})

	t.Run("PendingNilSentinelDoesNotMaskCommittedWatchOnInterPassFocusAndFailure", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var sizerW float32 = 40
				hasFocusStyle := true
				failPass1 := false
				focusedInInterPass := false
				boxRenders := 0

				boxView := newView(func(cx *Cx) Element {
					boxRenders++
					d := Div().ID("box").Size(50).Focusable().Background(base)
					if hasFocusStyle {
						d.FocusStyle(func(s *Style) { s.Background(foc) })
					}
					return d
				})
				faultView := newView(func(cx *Cx) Element {
					if failPass1 && focusedInInterPass {
						failPass1 = false
						panic("fail pass 1 after inter-pass focus")
					}
					return Div().ID("fault").Size(10)
				})
				sizerView := newView(func(cx *Cx) Element {
					return Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !hasFocusStyle {
							focusedInInterPass = true
							cx.Focus("root/box")
							cx.w.invalidate(faultView)
						}
					})
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Size(200).Child(Embed(sizerView), Embed(boxView), Embed(faultView))
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 180, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				expectBg(t, h, "root/box", base)

				var (
					buildErr        error
					styleDirtySeq   uint64
					focusAfterFail  string
					needsAfterFail  bool
					repainted       bool
					boxRendersPre   int
					boxRendersPost  int
					dirtyAfterPaint int
				)
				h.do(func() {
					sizerW = 80
					hasFocusStyle = false
					failPass1 = true
					h.w.invalidate(sizerView)
					h.w.invalidate(boxView)
					h.w.needsFrame = false
					_, buildErr = h.w.buildFrame()
					styleDirtySeq = h.w.styleDirty["root/box"]
					focusAfterFail = h.w.focus
					needsAfterFail = h.w.needsFrame
					boxRendersPre = boxRenders
					if !verify {
						// Exercise tryPaintFrame directly against the preserved Frame 0
						// without rebuilding boxView: styleDirty["root/box"] must refresh
						// the focus style cleanly on the repaint path.
						h.w.views[sizerView].dirty = false
						h.w.views[boxView].dirty = false
						h.w.views[faultView].dirty = false
						h.w.repaintBlocked = false
						h.w.focusAsked = ""
						h.w.revealFocus = false
						h.w.scrollCommands = nil
						h.w.needsFrame = false
						h.w.markPaintState("")
						h.w.produceFrame(true)
						repainted = h.w.presented != nil && h.w.presented.repainted
						boxRendersPost = boxRenders
						dirtyAfterPaint = len(h.w.styleDirty)
					} else {
						hasFocusStyle = true
						h.w.invalidate(boxView)
					}
				})
				if !focusedInInterPass {
					t.Fatal("inter-pass focus did not run")
				}
				if buildErr == nil || !strings.Contains(buildErr.Error(), "fail pass 1") {
					t.Fatalf("expected pass 1 failure error, got %v", buildErr)
				}
				if focusAfterFail != "root/box" {
					t.Fatalf("inter-pass focus lost after pass 1 failure: got %q, want root/box", focusAfterFail)
				}
				if styleDirtySeq == 0 {
					t.Fatal("pending nil sentinel masked committed styleWatch: styleDirty[root/box] == 0")
				}
				if !needsAfterFail {
					t.Fatal("pass 1 failure after inter-pass focus cleared needsFrame")
				}
				if !verify {
					if !repainted {
						t.Fatal("expected tryPaintFrame to refresh root/box without full rebuild")
					}
					if boxRendersPost != boxRendersPre {
						t.Fatalf("boxView unexpectedly rebuilt during repaint refresh: %d -> %d", boxRendersPre, boxRendersPost)
					}
					if dirtyAfterPaint != 0 {
						t.Fatalf("styleDirty not cleared after repaint refresh: len=%d", dirtyAfterPaint)
					}
				}
				expectBg(t, h, "root/box", foc)
			})
		}
	})

	t.Run("NonInheritedFrameClearsRemovedAndCancelStateWatches", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				showControls := true
				v := newView(func(cx *Cx) Element {
					d := Div().ID("root").Column().Size(240)
					if showControls {
						d.Child(
							Div().ID("foc").Size(40).Focusable().Background(base).
								FocusStyle(func(s *Style) { s.Background(foc) }),
							Div().ID("act").Size(40).Background(base).
								OnClick(func(*Cx) {}).
								ActiveStyle(func(s *Style) { s.Background(act) }),
						)
					} else {
						d.Child(Text("empty").ID("empty"))
					}
					return d
				})
				h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.Focus("root/foc")
				expectBg(t, h, "root/foc", foc)

				var capturedState *elemState
				h.do(func() {
					p := h.w.presentedNode("root/act").bounds.Center()
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
					h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: p.X, Y: p.Y, Clicks: 1})
					capturedState = h.w.states["root/act"]
					if capturedState == nil || capturedState.styleWatch == nil {
						t.Errorf("expected active styleWatch on captured act node: %+v", capturedState)
					}
				})

				// Removing both controls in a root rebuild produces a non-inherited frame
				// while simultaneously dropping focus and cancelling pressed capture.
				var buildErr error
				var wasInherited bool
				h.do(func() {
					showControls = false
					h.w.invalidate(v)
					h.w.needsFrame = false
					f, err := h.w.buildFrame()
					buildErr = err
					if err != nil || f == nil {
						return
					}
					wasInherited = f.inherited
					h.w.commit(f)
					if len(h.w.activeStyleWatches) != 0 {
						t.Errorf("non-inherited commit kept activeStyleWatches: %v", h.w.activeStyleWatches)
					}
					if capturedState != nil && capturedState.styleWatch != nil {
						t.Errorf("removed cancelState retained styleWatch: %+v", capturedState.styleWatch)
					}
					if len(h.w.styleDirty) != 0 {
						t.Errorf("removing focused and captured watch nodes leaked styleDirty: %v", h.w.styleDirty)
					}
				})
				if buildErr != nil {
					t.Fatalf("non-inherited buildFrame failed: %v", buildErr)
				}
				if wasInherited {
					t.Fatal("expected non-inherited full build frame")
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("DirectBuildFrameWithoutCommitNoLeak", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				addHover := false
				v := newView(func(cx *Cx) Element {
					d := Div().ID("box").Size(50).Background(base)
					if addHover {
						d.HoverStyle(func(s *Style) { s.Background(hov) })
					}
					return Div().ID("root").Size(160).Child(d)
				})
				h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 160, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.do(func() {
					addHover = true
					h.w.invalidate(v)
					f, err := h.w.buildFrame()
					if err != nil || f == nil {
						t.Errorf("direct buildFrame failed: f=%v err=%v", f, err)
						return
					}
					// Do NOT commit f.
					if h.w.frameTx != nil {
						t.Error("w.frameTx remained non-nil after buildFrame returned")
					}
					if h.w.frameTxScratch == nil || !h.w.frameTxScratch.styleCommitPending {
						t.Error("expected styleCommitPending=true on frameTxScratch after successful buildFrame")
					}
					if st := h.w.states["root/box"]; st != nil && st.styleWatch != nil {
						t.Errorf("uncommitted buildFrame mutated committed st.styleWatch: %+v", st.styleWatch)
					}
					// Hovering while uncommitted must not consult pendingStyleWatch.
					h.w.setStateHovered("root/box", h.w.state("root/box"), true)
					if len(h.w.styleDirty) != 0 {
						t.Errorf("hover after uncommitted buildFrame dirtied styleDirty: %v", h.w.styleDirty)
					}
					h.w.setStateHovered("root/box", h.w.states["root/box"], false)

					// Subsequent buildFrame resets stale frameTxScratch before rebuilding static.
					addHover = false
					h.w.invalidate(v)
					f2, err := h.w.buildFrame()
					if err != nil || f2 == nil {
						t.Errorf("second buildFrame failed: f=%v err=%v", f2, err)
						return
					}
					h.w.commit(f2)
					if h.w.frameTxScratch.styleCommitPending || len(h.w.frameTxScratch.pendingStyleOps) != 0 {
						t.Errorf("frameTxScratch not reset after commit: pending=%v ops=%d",
							h.w.frameTxScratch.styleCommitPending, len(h.w.frameTxScratch.pendingStyleOps))
					}
					if st := h.w.states["root/box"]; st != nil && st.styleWatch != nil {
						t.Errorf("static commit retained styleWatch from dropped buildFrame: %+v", st.styleWatch)
					}
				})
				noErrors(t, h)
			})
		}
	})

	t.Run("FirstFrameMultiPassAddedFocusStyle", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				boxView := newView(func(cx *Cx) Element {
					return Div().ID("box").Size(50).Focusable().Background(base).
						FocusStyle(func(s *Style) { s.Background(foc) })
				})
				sizerView := newView(func(cx *Cx) Element {
					return Div().ID("sizer").Width(60).Height(20).OnSizeChange(func(cx *Cx, _ Size) {
						cx.Focus("root/box")
					})
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Size(200).Child(Embed(sizerView), Embed(boxView))
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				if got := h.Focused(); got != "root/box" {
					t.Fatalf("focused = %q, want root/box", got)
				}
				expectBg(t, h, "root/box", foc)
			})
		}
	})

	t.Run("DetachNodeBuildPathRebuildIsolation", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				childTick := 0
				failChild := false
				inner := newView(func(cx *Cx) Element {
					if failChild {
						panic("reject inner path rebuild")
					}
					return Text("t:" + string(rune('a'+childTick))).ID("lbl")
				})
				root := newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Size(200).Child(
						Div().ID("wrap").Size(80).Background(base).
							HoverStyle(func(s *Style) { s.Background(hov) }).
							Child(Embed(inner)),
					)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				var committedNB *nodeBuild
				h.do(func() {
					pn := h.w.presentedNode("root/wrap")
					st := h.w.states["root/wrap"]
					if pn == nil || st == nil || st.styleWatch == nil || st.styleWatch.nb != pn.nodeBuild {
						t.Errorf("expected initial committed watch on root/wrap: pn=%+v st=%+v", pn, st)
						return
					}
					committedNB = pn.nodeBuild
				})

				// Trigger path rebuild that fails: committed st.styleWatch.nb must stay on committedNB.
				h.do(func() {
					failChild = true
					h.w.invalidate(inner)
				})
				if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "reject inner path rebuild") {
					t.Fatalf("expected inner path failure error, got %v", errs)
				}
				h.do(func() {
					st := h.w.states["root/wrap"]
					if st == nil || st.styleWatch == nil || st.styleWatch.nb != committedNB {
						t.Errorf("failed path rebuild mutated committed st.styleWatch.nb: got=%+v want=%p",
							st, committedNB)
					}
				})

				// Recover and commit a normal path rebuild: st.styleWatch.nb must match winning nodeBuild.
				update(h, inner, func() {
					failChild = false
					childTick++
				})
				h.do(func() {
					pn := h.w.presentedNode("root/wrap")
					st := h.w.states["root/wrap"]
					if pn == nil || st == nil || st.styleWatch == nil || st.styleWatch.nb != pn.nodeBuild {
						t.Errorf("committed path rebuild watch mismatch: pn=%+v st=%+v", pn, st)
					}
				})
				if err := h.Hover("root/wrap"); err != nil {
					t.Fatal(err)
				}
				expectBg(t, h, "root/wrap", hov)
			})
		}
	})

	t.Run("CloseRuntimeClearsFrameTxAndActiveStyleWatches", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(120).Background(base).
				HoverStyle(func(s *Style) { s.Background(hov) })
		})
		h := NewHeadless(v, HeadlessOptions{Width: 120, Height: 120})
		noErrors(t, h)
		h.do(func() {
			if len(h.w.activeStyleWatches) == 0 {
				t.Error("expected activeStyleWatches populated before close")
			}
		})
		h.Close()
		if h.w.frameTx != nil || h.w.frameTxScratch != nil || h.w.activeStyleWatches != nil {
			t.Fatalf("closeRuntime retained frameTx state: tx=%p scratch=%p active=%v",
				h.w.frameTx, h.w.frameTxScratch, h.w.activeStyleWatches)
		}
	})

	t.Run("InheritedChildViewCrossTypeReplacementClearsStyleWatch", func(t *testing.T) {
		replacements := []struct {
			name  string
			build func() Element
		}{
			{"WebView", func() Element { return WebView("target").Width(60).Height(30).Background(base) }},
			{"Image", func() Element { return Image(staticImg).ID("target").Width(60).Height(30) }},
			{"StaticDiv", func() Element { return Div().ID("target").Width(60).Height(30).Background(base) }},
		}
		for _, tc := range replacements {
			t.Run(tc.name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
						if !verify {
							t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
						}
						replaced := false
						keepView := newView(func(cx *Cx) Element {
							return Div().ID("keep").Size(20).Background(base)
						})
						child := newView(func(cx *Cx) Element {
							if replaced {
								return tc.build()
							}
							return Div().ID("target").Width(60).Height(30).Background(base).
								HoverStyle(func(s *Style) { s.Background(hov) })
						})
						root := newView(func(cx *Cx) Element {
							return Div().ID("root").Column().Size(200).Child(
								Embed(keepView),
								Embed(child),
							)
						})
						h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: verify})
						defer h.Close()
						noErrors(t, h)

						// Updating only the child view produces an inherited frame
						// (f.inherited is true at Boundary 1 before commitLiveness clears it).
						var (
							buildErr  error
							inherited bool
							genBefore uint64
						)
						h.do(func() {
							replaced = true
							h.w.invalidate(child)
							h.w.needsFrame = false
							f, err := h.w.buildFrame()
							buildErr = err
							if err != nil || f == nil {
								return
							}
							inherited = f.inherited
							h.w.commit(f)
							genBefore = h.w.gen
							if st := h.w.states["root/target"]; st != nil && st.styleWatch != nil {
								t.Errorf("inherited replacement %s kept stale styleWatch: %+v", tc.name, st.styleWatch)
							}
							if hasActiveStyleWatch(h.w, "root/target") {
								t.Errorf("inherited replacement %s kept activeStyleWatches entry", tc.name)
							}
							assertActiveStyleWatchInvariants(t, h.w)
						})
						if buildErr != nil {
							t.Fatalf("inherited child rebuild failed: %v", buildErr)
						}
						if !inherited {
							t.Fatal("expected inherited frame on child-only view rebuild")
						}
						noErrors(t, h)
						if err := h.Hover("root/target"); err != nil {
							t.Fatal(err)
						}
						h.do(func() {
							if h.w.gen != genBefore || h.w.needsFrame || len(h.w.styleDirty) != 0 {
								t.Errorf("hovering inherited replacement %s emitted frame/dirty: gen=%d->%d needsFrame=%v dirty=%v",
									tc.name, genBefore, h.w.gen, h.w.needsFrame, h.w.styleDirty)
							}
						})
					})
				}
			})
		}
	})

	t.Run("NonInheritedShareViewPreservesStyleWatch", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var sizerW float32 = 40
				showGone := true
				childRenders := 0
				sizedPass := false
				sharedChild := newView(func(cx *Cx) Element {
					childRenders++
					return Div().ID("shared").Size(40).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) })
				})
				root := newView(func(cx *Cx) Element {
					// OnSizeChange triggers a second pass (w.passSeq == committedPass+2),
					// where canKeepView returns false while sharedChild's viewInput is
					// unchanged, forcing reuseView onto shareView with f.inherited == false.
					d := Div().ID("root").Column().Size(200).Child(
						Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width == 80 && !sizedPass {
								sizedPass = true
								showGone = false
								cx.Notify()
							}
						}),
						Div().ID("outer").Size(40).Background(base).
							HoverStyle(func(s *Style) { s.Background(hov) }),
						Embed(sharedChild),
					)
					if showGone {
						d.Child(Div().ID("gone").Size(40).Background(base).
							HoverStyle(func(s *Style) { s.Background(hov) }))
					}
					return d
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				var (
					buildErr     error
					wasInherited bool
					childBefore  int
					childAfter   int
					reusedBefore int
					reusedAfter  int
					sharedKept   bool
					outerKept    bool
					goneCleared  bool
					activeCount  int
				)
				h.do(func() {
					childBefore = childRenders
					reusedBefore = h.w.reusedViews
					sizerW = 80
					h.w.invalidate(root)
					h.w.needsFrame = false
					f, err := h.w.buildFrame()
					buildErr = err
					if err != nil || f == nil {
						return
					}
					wasInherited = f.inherited
					childAfter = childRenders
					reusedAfter = h.w.reusedViews
					h.w.commit(f)
					assertActiveStyleWatchInvariants(t, h.w)
					sharedKept = hasActiveStyleWatch(h.w, "root/shared")
					outerKept = hasActiveStyleWatch(h.w, "root/outer")
					goneCleared = !hasActiveStyleWatch(h.w, "root/gone")
					activeCount = len(h.w.activeStyleWatches)
				})
				if buildErr != nil {
					t.Fatalf("non-inherited shareView buildFrame failed: %v", buildErr)
				}
				if !sizedPass {
					t.Fatal("OnSizeChange did not trigger second pass")
				}
				if wasInherited {
					t.Fatal("expected non-inherited frame on second pass with shareView child")
				}
				if !verify && (childAfter != childBefore || reusedAfter <= reusedBefore) {
					t.Fatalf("sharedChild did not take shareView path: renders %d->%d reused %d->%d",
						childBefore, childAfter, reusedBefore, reusedAfter)
				}
				if !sharedKept || !outerKept || !goneCleared || activeCount != 2 {
					t.Fatalf("non-inherited shareView watch reconciliation mismatch: shared=%v outer=%v goneCleared=%v active=%d",
						sharedKept, outerKept, goneCleared, activeCount)
				}
				noErrors(t, h)
				if err := h.Hover("root/shared"); err != nil {
					t.Fatal(err)
				}
				expectBg(t, h, "root/shared", hov)
				noErrors(t, h)
			})
		}
	})

	t.Run("SinglePassStaticSiblingsKeepLazyIndexNilAndSwapRemoveIdx", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				tick := 0
				showW1 := true
				v := newView(func(cx *Cx) Element {
					d := Div().ID("root").Column().Size(240).Child(
						Div().ID("sdiv").Size(20).Background(base),
						Text("t:"+string(rune('0'+tick))).ID("stext"),
						Icon(IconCheck).ID("sicon").FontSize(14),
						Image(staticImg).ID("simg").Width(20).Height(20),
						Div().ID("w0").Size(30).Background(base).
							HoverStyle(func(s *Style) { s.Background(hov) }),
					)
					if showW1 {
						d.Child(Div().ID("w1").Size(30).Background(base).
							HoverStyle(func(s *Style) { s.Background(hov) }))
					}
					d.Child(Div().ID("w2").Size(30).Background(base).
						HoverStyle(func(s *Style) { s.Background(hov) }))
					return d
				})
				h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				// Steady single-pass rebuild with mixed static siblings must keep
				// pendingStyleIdx nil and take the fast commit path.
				var (
					buildErr   error
					idxNil     bool
					fastCommit bool
					opsLen     int
					passCount  int
				)
				h.do(func() {
					tick++
					h.w.invalidate(v)
					h.w.needsFrame = false
					f, err := h.w.buildFrame()
					buildErr = err
					if err != nil || f == nil {
						return
					}
					tx := h.w.frameTxScratch
					idxNil = tx.pendingStyleIdx == nil
					fastCommit = tx.canFastCommit(h.w, f.gen)
					opsLen = len(tx.pendingStyleOps)
					passCount = tx.passCount
					h.w.commit(f)
					assertActiveStyleWatchInvariants(t, h.w)
				})
				if buildErr != nil {
					t.Fatalf("steady single-pass buildFrame failed: %v", buildErr)
				}
				if !idxNil || !fastCommit || opsLen != 3 || passCount != 1 {
					t.Fatalf("single-pass fast path broken: idxNil=%v fastCommit=%v ops=%d passCount=%d",
						idxNil, fastCommit, opsLen, passCount)
				}
				noErrors(t, h)

				// Removing middle watch w1 exercises swap-remove of w2 into w1's slot
				// while preserving activeIdx invariants on both surviving watches.
				update(h, v, func() {
					showW1 = false
				})
				noErrors(t, h)
				h.do(func() {
					assertActiveStyleWatchInvariants(t, h.w)
					if len(h.w.activeStyleWatches) != 2 {
						t.Errorf("activeStyleWatches len = %d, want 2", len(h.w.activeStyleWatches))
					}
					if hasActiveStyleWatch(h.w, "root/w1") {
						t.Error("removed middle watch root/w1 still active")
					}
					if !hasActiveStyleWatch(h.w, "root/w0") || !hasActiveStyleWatch(h.w, "root/w2") {
						t.Error("surviving watches root/w0 and root/w2 missing after swap-remove")
					}
				})
				if err := h.Hover("root/w0"); err != nil {
					t.Fatal(err)
				}
				expectBg(t, h, "root/w0", hov)
				if err := h.Hover("root/w2"); err != nil {
					t.Fatal(err)
				}
				expectBg(t, h, "root/w2", hov)
				noErrors(t, h)
			})
		}
	})
}

func TestTruthIsolationBuildFocusAndInterPass(t *testing.T) {
	base, foc := RGB(0x202020), RGB(0x228844)

	t.Run("BuildTimeRefFocusFailureRestoresSixFieldsAndZeroIdleSpin", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var targetRef Ref
				showB := false
				failAfterRef := false
				popupOpen := true
				dismissCount := 0

				root := newView(func(cx *Cx) Element {
					d := Div().ID("root").Column().Size(240).Child(
						Div().ID("a").Size(40).Focusable().Background(base).
							FocusStyle(func(s *Style) { s.Background(foc) }),
					)
					if popupOpen {
						pop := Anchored(
							Div().ID("popup-body").Size(80).Child(
								Div().ID("pbtn").Size(30).Focusable(),
							),
						).OnDismiss(func(cx *Cx) {
							dismissCount++
							popupOpen = false
							cx.Notify()
						})
						d.Child(Div().ID("anchor").Size(20).Child(pop))
					}
					if showB {
						d.Child(Div().ID("b").Size(40).Focusable().Ref(&targetRef))
						if failAfterRef {
							// Fail after attachRef has mutated focus and dismissed map.
							d.Child(Div().ID("b"))
						}
					}
					return d
				})
				h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.Focus("root/anchor/popup-body/pbtn")
				noErrors(t, h)

				var beforeFocus, beforePrev, beforeWant string
				var beforeVisible, beforeReveal bool
				var beforeDismissedIn *frame
				var beforeDismissedLen int
				h.do(func() {
					beforeFocus = h.w.focus
					beforePrev = h.w.focusBefore
					beforeVisible = h.w.focusVisible
					beforeWant = h.w.focusWant
					beforeReveal = h.w.revealFocus
					beforeDismissedIn = h.w.dismissedIn
					beforeDismissedLen = len(h.w.dismissed)
				})

				// Trigger Ref.Focus during build followed by a build failure.
				h.do(func() {
					showB = true
					failAfterRef = true
					h.w.invalidate(root)
					targetRef.Focus(&Cx{w: h.w, view: root})
				})
				if len(h.Errors()) == 0 {
					t.Fatal("expected duplicate ID error on failed Ref.Focus build")
				}

				var genAfterFailure uint64
				h.do(func() {
					genAfterFailure = h.w.gen
					if h.w.focus != beforeFocus ||
						h.w.focusBefore != beforePrev ||
						h.w.focusVisible != beforeVisible ||
						h.w.focusWant != beforeWant ||
						h.w.revealFocus != beforeReveal {
						t.Errorf("failed Ref.Focus build did not restore focus fields: got=(%q,%q,%v,%q,%v) want=(%q,%q,%v,%q,%v)",
							h.w.focus, h.w.focusBefore, h.w.focusVisible, h.w.focusWant, h.w.revealFocus,
							beforeFocus, beforePrev, beforeVisible, beforeWant, beforeReveal)
					}
					if h.w.dismissedIn != beforeDismissedIn || len(h.w.dismissed) != beforeDismissedLen {
						t.Errorf("failed Ref.Focus build leaked dismissed state: in=%p(want %p) len=%d(want %d)",
							h.w.dismissedIn, beforeDismissedIn, len(h.w.dismissed), beforeDismissedLen)
					}
					if h.w.needsFrame {
						t.Error("failed build-time Ref.Focus left needsFrame=true (idle spin)")
					}
					if len(h.w.styleDirty) != 0 {
						t.Errorf("failed build-time Ref.Focus leaked styleDirty: %v", h.w.styleDirty)
					}
					if dismissCount != 0 {
						t.Errorf("failed build ran popup OnDismiss %d times", dismissCount)
					}
				})

				// Verify zero idle spin: settling does not build extra frames.
				h.Settle()
				h.do(func() {
					if h.w.gen != genAfterFailure {
						t.Errorf("idle spin after failed build-time focus: gen %d -> %d", genAfterFailure, h.w.gen)
					}
				})

				// Because dismissed was reverted, Escape still dismisses the popup normally.
				if !verify {
					h.do(func() {
						showB = false
						failAfterRef = false
						h.w.repaintBlocked = false
						h.w.views[root].dirty = false
						h.w.refAsk.clearFocus()
					})
					if err := h.Press("escape"); err != nil {
						t.Fatal(err)
					}
					if dismissCount != 1 {
						t.Fatalf("popup OnDismiss count after Escape = %d, want 1", dismissCount)
					}
				}
			})
		}
	})

	t.Run("BuildTimeCloseMenuAndCalendarFocusFailureRollback", func(t *testing.T) {
		t.Run("closeBuiltMenu", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					emptyItems := false
					failAfterMenu := false
					root := newView(func(cx *Cx) Element {
						d := Div().ID("root").Column().Size(240).Child(
							Div().ID("opener").Size(60).Focusable().ContextMenu(func(cx *Cx) []MenuItem {
								if emptyItems {
									return nil
								}
								return []MenuItem{{ID: "one", Title: "One", OnSelect: func(*Cx) {}}}
							}),
						)
						if failAfterMenu {
							d.Child(Div().ID("opener"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 200, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					// Open the context menu so focus moves inside root/opener/menu.
					h.do(func() {
						p := h.w.presentedNode("root/opener").bounds.Center()
						h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonSecondary, X: p.X, Y: p.Y, Clicks: 1})
						h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonSecondary, X: p.X, Y: p.Y})
					})
					noErrors(t, h)
					if !strings.HasPrefix(h.Focused(), "root/opener/menu") {
						t.Fatalf("expected menu focus before failure, got %q", h.Focused())
					}
					var beforeFocus, beforePrev string
					var beforeVisible bool
					h.do(func() {
						beforeFocus = h.w.focus
						beforePrev = h.w.focusBefore
						beforeVisible = h.w.focusVisible
					})

					// Empty menu items trigger closeBuiltMenu during build, then duplicate ID fails the frame.
					h.do(func() {
						emptyItems = true
						failAfterMenu = true
						h.w.invalidate(root)
					})
					if len(h.Errors()) == 0 {
						t.Fatal("expected build failure after closeBuiltMenu")
					}
					h.do(func() {
						if h.w.focus != beforeFocus || h.w.focusBefore != beforePrev || h.w.focusVisible != beforeVisible {
							t.Errorf("closeBuiltMenu failure did not restore focus: got=(%q,%q,%v) want=(%q,%q,%v)",
								h.w.focus, h.w.focusBefore, h.w.focusVisible, beforeFocus, beforePrev, beforeVisible)
						}
						if h.w.needsFrame {
							t.Error("closeBuiltMenu failure left needsFrame=true")
						}
					})
				})
			}
		})

		t.Run("calendarBuildFocus", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					minDay := DateOf(2026, time.June, 1)
					failBuild := false
					root := newView(func(cx *Cx) Element {
						d := Div().ID("root").Column().Size(360).Child(
							Calendar("cal", DateOf(2026, time.June, 5)).Min(minDay),
						)
						if failBuild {
							d.Child(Div().ID("cal"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					oldDayID := calendarDayID("root/cal", DateOf(2026, time.June, 5))
					h.Focus(oldDayID)
					noErrors(t, h)
					if got := h.Focused(); got != oldDayID {
						t.Fatalf("initial calendar focus = %q, want %q", got, oldDayID)
					}
					var beforePrev string
					var beforeVisible bool
					h.do(func() {
						beforePrev = h.w.focusBefore
						beforeVisible = h.w.focusVisible
					})

					// Raising Min past June 5 makes Calendar call w.setFocusID during build,
					// followed by a duplicate ID failure in the same pass.
					h.do(func() {
						minDay = DateOf(2026, time.June, 10)
						failBuild = true
						h.w.invalidate(root)
					})
					if len(h.Errors()) == 0 {
						t.Fatal("expected build failure after Calendar setFocusID")
					}
					h.do(func() {
						if h.w.focus != oldDayID || h.w.focusBefore != beforePrev || h.w.focusVisible != beforeVisible {
							t.Errorf("calendar build focus failure did not restore focus: got=(%q,%q,%v) want=(%q,%q,%v)",
								h.w.focus, h.w.focusBefore, h.w.focusVisible, oldDayID, beforePrev, beforeVisible)
						}
						if h.w.needsFrame {
							t.Error("calendar build focus failure left needsFrame=true")
						}
					})
				})
			}
		})

		t.Run("rangeCalendarLayoutFocus", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					var boxW float32 = 760
					failAfterLayoutMove := false
					sawLayoutFocusMove := false
					start := DateOf(2026, time.June, 5)
					end := DateOf(2026, time.July, 10)
					oldDayID := rangeCalendarDayID("root/rc", DateOf(2026, time.June, 1), 2, end)
					var h *Headless
					root := newView(func(cx *Cx) Element {
						return Div().ID("root").Column().Width(boxW).Height(400).Child(
							RangeCalendar("rc", DateRange{Start: start, End: end}).Months(2),
							Canvas(func(*Painter) {
								if failAfterLayoutMove && h.w.focus != oldDayID {
									sawLayoutFocusMove = true
									panic("reject pass 1 after range calendar layout focus move")
								}
							}).ID("fault").Size(10),
						)
					})
					h = NewHeadless(root, HeadlessOptions{Width: 800, Height: 420, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					// Click a day in the second month (month index 1) while 2 months are shown
					// so focusedDay and window focus move onto grid-1.
					if err := h.Click(oldDayID); err != nil {
						t.Fatal(err)
					}
					noErrors(t, h)
					if got := h.Focused(); got != oldDayID {
						t.Fatalf("initial range calendar focus = %q, want %q", got, oldDayID)
					}
					var beforePrev string
					var beforeVisible bool
					h.do(func() {
						beforePrev = h.w.focusBefore
						beforeVisible = h.w.focusVisible
					})

					// Narrowing boxW forces measureRangeCalendars to collapse from 2 months to 1,
					// calling b.w.setFocusID during layout and triggering passRelayout; fail Pass 1.
					var buildErr error
					var afterFocus, afterPrev string
					var afterVisible, afterNeeds bool
					h.do(func() {
						boxW = 300
						failAfterLayoutMove = true
						h.w.invalidate(root)
						h.w.needsFrame = false
						_, buildErr = h.w.buildFrame()
						afterFocus = h.w.focus
						afterPrev = h.w.focusBefore
						afterVisible = h.w.focusVisible
						afterNeeds = h.w.needsFrame
					})
					if !sawLayoutFocusMove {
						t.Fatal("measureRangeCalendars did not move focus during layout pass 0")
					}
					if buildErr == nil || !strings.Contains(buildErr.Error(), "reject pass 1") {
						t.Fatalf("expected build failure on narrowed RangeCalendar pass 1, got %v", buildErr)
					}
					if afterFocus != oldDayID || afterPrev != beforePrev || afterVisible != beforeVisible {
						t.Fatalf("range calendar layout focus failure did not restore focus: got=(%q,%q,%v) want=(%q,%q,%v)",
							afterFocus, afterPrev, afterVisible, oldDayID, beforePrev, beforeVisible)
					}
					if afterNeeds {
						t.Fatal("range calendar layout focus failure left needsFrame=true")
					}
				})
			}
		})
	})

	t.Run("InterPassLegitimateFocusAdvancesBaselineAndSurvivesLaterFailure", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var refB Ref
				attachRefB := false
				var sizerW float32 = 40
				failPass1 := false
				moveAgainInPass1 := false
				interPassRan := false
				sawBuildFocusB := false

				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !interPassRan {
							interPassRan = true
							sawBuildFocusB = cx.w.focus == "root/b"
							cx.Focus("root/c")
						}
					})
					b := Div().ID("b").Size(30).Focusable()
					if attachRefB {
						b.Ref(&refB)
					}
					d := Div().ID("root").Column().Size(240).Child(
						sizer,
						Div().ID("a").Size(30).Focusable(),
						b,
						Div().ID("c").Size(30).Focusable().Background(base).
							FocusStyle(func(s *Style) { s.Background(foc) }),
						Div().ID("d").Size(30).Focusable(),
					)
					if interPassRan && moveAgainInPass1 {
						cx.w.setFocusID("root/d")
					}
					if interPassRan && failPass1 {
						failPass1 = false
						moveAgainInPass1 = false
						d.Child(Div().ID("a")) // fail Pass 1
					}
					return d
				})
				h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				h.Focus("root/a")
				noErrors(t, h)

				// Pass 0 attaches refB and moves focus in build -> root/b; OnSizeChange
				// legitimately calls cx.Focus("root/c"); Pass 1 mutates focus to root/d
				// then fails. Rollback must restore to the inter-pass baseline root/c.
				var focusBeforeBuild string
				h.do(func() {
					refB.Focus(&Cx{w: h.w, view: root})
					focusBeforeBuild = h.w.focus
					attachRefB = true
					sizerW = 80
					failPass1 = true
					moveAgainInPass1 = true
					h.w.invalidate(root)
				})
				if focusBeforeBuild != "root/a" {
					t.Fatalf("unattached refB.Focus moved focus synchronously before build: got %q, want root/a", focusBeforeBuild)
				}
				if !interPassRan {
					t.Fatal("inter-pass cx.Focus did not run")
				}
				if !sawBuildFocusB {
					t.Fatal("Pass 0 build-time attachRef did not move focus to root/b before OnSizeChange")
				}
				if len(h.Errors()) == 0 {
					t.Fatal("expected Pass 1 build error")
				}
				if got := h.Focused(); got != "root/c" {
					t.Fatalf("focus after Pass 1 failure = %q, want inter-pass baseline root/c", got)
				}
				expectBg(t, h, "root/c", foc)
			})
		}
	})

	t.Run("ClosedWindowFailureDoesNotReattachFocusSnapshot", func(t *testing.T) {
		var refB Ref
		var sizerW float32 = 40
		closeInInterPass := false

		root := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(200).Child(
				Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
					if closeInInterPass && sz.Width == 80 {
						closeInInterPass = false
						cx.Window().Close()
					}
				}),
				Div().ID("a").Size(30).Focusable(),
				Div().ID("b").Size(30).Focusable().Ref(&refB),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 180})
		defer h.Close()
		noErrors(t, h)
		h.Focus("root/a")
		noErrors(t, h)

		h.do(func() {
			sizerW = 80
			closeInInterPass = true
			h.w.invalidate(root)
			refB.Focus(&Cx{w: h.w, view: root})
		})
		if !h.w.closed || h.w.needsFrame || h.w.frameTx != nil || h.w.frameTxScratch != nil || h.w.activeStyleWatches != nil {
			t.Fatalf("closed window retained candidate state: closed=%v needsFrame=%v tx=%p scratch=%p watches=%v",
				h.w.closed, h.w.needsFrame, h.w.frameTx, h.w.frameTxScratch, h.w.activeStyleWatches)
		}
	})

	t.Run("FinishSuccessInterPassStandaloneMarkDirtyPreservedAndPairedZeroExtraFrame", func(t *testing.T) {
		t.Run("pairedDirtyZeroExtraFrame", func(t *testing.T) {
			var fit Size
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Child(
					Div().ID("canvas").Grow(1).OnSizeChange(func(cx *Cx, sz Size) {
						fit = sz
					}).Child(Div().ID("fill").Width(fit.Width / 2).Height(fit.Height / 2)),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			if got := frames(h); got != 1 {
				t.Fatalf("paired inter-pass dirty built %d frames, want 1", got)
			}
		})

		t.Run("standaloneExternalMarkDirtyPreserved", func(t *testing.T) {
			runObserved := func(t *testing.T, emitStandalone bool) (needsAfterBuild bool, producedDelta uint64) {
				t.Helper()
				var sizerW float32 = 40
				triggered := false
				v := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Size(200).Child(
						Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width == 80 && !triggered {
								triggered = true
								if emitStandalone {
									// Standalone non-dirty-set markDirty inside an Observed view
									// must survive w.needsFrame restoration in buildFrameWithFallback.
									cx.w.markDirty()
								}
							}
						}),
					)
				})}
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				// Direct buildFrame check with w.needsFrame cleared first (matching produceFrame).
				var buildErr error
				h.do(func() {
					sizerW = 80
					h.w.invalidate(v)
					h.w.needsFrame = false
					f, err := h.w.buildFrame()
					buildErr = err
					if err != nil || f == nil {
						return
					}
					needsAfterBuild = h.w.needsFrame
					h.w.commit(f)
				})
				if buildErr != nil {
					t.Fatalf("buildFrame failed: %v", buildErr)
				}
				if !triggered {
					t.Fatal("Observed OnSizeChange did not fire")
				}
				noErrors(t, h)

				// Full produceFrame contrast: without standalone markDirty, resizing builds
				// exactly 1 frame; with standalone markDirty, an extra frame is scheduled.
				var sizerW2 float32 = 40
				triggered2 := false
				v2 := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
					return Div().ID("root").Column().Size(200).Child(
						Div().ID("sizer").Width(sizerW2).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width == 80 && !triggered2 {
								triggered2 = true
								if emitStandalone {
									cx.w.markDirty()
								}
							}
						}),
					)
				})}
				h2 := NewHeadless(v2, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: true})
				defer h2.Close()
				noErrors(t, h2)
				before := frames(h2)
				update(h2, v2, func() { sizerW2 = 80 })
				noErrors(t, h2)
				if !triggered2 {
					t.Fatal("Observed OnSizeChange did not fire in produceFrame contrast")
				}
				return needsAfterBuild, frames(h2) - before
			}

			ctrlNeeds, ctrlFrames := runObserved(t, false)
			if ctrlNeeds {
				t.Fatal("control Observed OnSizeChange without standalone markDirty left needsFrame=true")
			}
			if ctrlFrames != 1 {
				t.Fatalf("control Observed OnSizeChange built %d frames, want 1", ctrlFrames)
			}

			standNeeds, standFrames := runObserved(t, true)
			if !standNeeds {
				t.Fatal("finishSuccessInterPass dropped standalone inter-pass markDirty request")
			}
			if standFrames < 2 {
				t.Fatalf("standalone inter-pass markDirty built %d frames, want >= 2", standFrames)
			}
		})
	})

	t.Run("BuildTimeFocusSideEffectsDeferredOnFailureAndAppliedOnCommit", func(t *testing.T) {
		t.Run("menuBar", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					var destRef Ref
					showDest := false
					failBuild := false
					root := newView(func(cx *Cx) Element {
						d := Div().ID("app").Column().Size(360).Child(
							Div().ID("header").Row().Child(MenuBar()),
						)
						if showDest {
							d.Child(Button("dest", "Dest").Ref(&destRef))
						}
						if failBuild {
							d.Child(Div().ID("header"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 360, Height: 240, verifyIncremental: verify})
					defer h.Close()
					setMenuBarTestMenus(t, h, Menu{
						Title: "File",
						Items: []MenuItem{{Title: "Open", OnSelect: func(*Cx) {}}},
					})
					noErrors(t, h)

					if err := h.Press("f10"); err != nil {
						t.Fatal(err)
					}
					var menuOpenBefore bool
					var barFocusBefore bool
					h.do(func() {
						barFocusBefore = h.w.menuBarFocus != nil
						if st := h.w.states[menuBarTestFirst]; st != nil && st.menu != nil {
							menuOpenBefore = st.menu.open
						}
					})
					if !barFocusBefore || !menuOpenBefore {
						t.Fatalf("expected active menuBar popup before failure: barFocus=%v open=%v", barFocusBefore, menuOpenBefore)
					}

					// Build-time attachRef moves focus out of the menu bar then fails:
					// menuBarFocus and open menu state must remain untouched.
					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						showDest = true
						failBuild = true
						h.w.invalidate(root)
					})
					if len(h.Errors()) == 0 {
						t.Fatal("expected duplicate ID error on failed menuBar focus build")
					}
					h.do(func() {
						if h.w.menuBarFocus == nil {
							t.Error("failed build-time focus cleared menuBarFocus")
						}
						if st := h.w.states[menuBarTestFirst]; st == nil || st.menu == nil || !st.menu.open {
							t.Error("failed build-time focus closed menuBar popup")
						}
					})

					// Recover and commit: deferred side effects close menuBar popup and clear menuBarFocus.
					errCount := len(h.Errors())
					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						failBuild = false
						h.w.invalidate(root)
					})
					if got := h.Errors(); len(got) != errCount {
						t.Fatalf("unexpected errors on menuBar commit: %v", got[errCount:])
					}
					h.do(func() {
						if h.w.focus != "app/dest" {
							t.Errorf("committed focus = %q, want app/dest", h.w.focus)
						}
						if h.w.menuBarFocus != nil {
							t.Errorf("committed focus move out of menuBar retained menuBarFocus=%+v", h.w.menuBarFocus)
						}
						if st := h.w.states[menuBarTestFirst]; st != nil && st.menu != nil && st.menu.open {
							t.Error("committed focus move out of menuBar left popup open")
						}
					})
				})
			}
		})

		t.Run("toolbar", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					var b2Ref Ref
					attachB2Ref := false
					failBuild := false
					root := newView(func(cx *Cx) Element {
						b2 := Button("b2", "Two")
						if attachB2Ref {
							b2.Ref(&b2Ref)
						}
						tb := Toolbar("tb").Width(240).Child(Button("b1", "One"), b2)
						d := Div().ID("root").Column().Size(320).Child(tb)
						if failBuild {
							d.Child(Div().ID("tb"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 180, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)
					h.Focus("root/tb/b1")
					noErrors(t, h)

					var tbBeforeBuild string
					h.do(func() {
						tbBeforeBuild = h.w.toolbarFocus["root/tb"]
						// b2 is already in w.presented, but b2Ref is unattached in Frame 0
						// so Focus queues refAsk.focus and executes during build.
						b2Ref.Focus(&Cx{w: h.w, view: root})
						attachB2Ref = true
						failBuild = true
						h.w.invalidate(root)
					})
					if tbBeforeBuild != "root/tb/b1" {
						t.Fatalf("toolbarFocus before failed build = %q, want root/tb/b1", tbBeforeBuild)
					}
					if len(h.Errors()) == 0 {
						t.Fatal("expected build error on failed toolbar focus build")
					}
					h.do(func() {
						if got := h.w.toolbarFocus["root/tb"]; got != "root/tb/b1" {
							t.Errorf("failed build-time focus mutated toolbarFocus: got %q, want root/tb/b1", got)
						}
					})

					errCount := len(h.Errors())
					h.do(func() {
						b2Ref.Focus(&Cx{w: h.w, view: root})
						failBuild = false
						h.w.invalidate(root)
					})
					if got := h.Errors(); len(got) != errCount {
						t.Fatalf("unexpected errors on toolbar commit: %v", got[errCount:])
					}
					h.do(func() {
						if got := h.w.toolbarFocus["root/tb"]; got != "root/tb/b2" {
							t.Errorf("committed build-time focus toolbarFocus = %q, want root/tb/b2", got)
						}
					})
				})
			}
		})

		t.Run("gridView", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					var destRef Ref
					showDest := false
					failBuild := false
					items := intKeys(4)
					root := newView(func(cx *Cx) Element {
						d := Div().ID("root").Column().Size(320).Child(
							GridView("grid", Slice(items, rowKey), func(_ *Cx, _ rowItem, _ int) Element {
								return Div().ID("cell").Size(40).Focusable()
							}).CellSize(60, 40).Width(200).Height(120),
						)
						if showDest {
							d.Child(Button("dest", "Dest").Ref(&destRef))
						}
						if failBuild {
							d.Child(Div().ID("dest"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					h.Focus("root/grid/0/cell")
					noErrors(t, h)
					var gridSt *gridState
					h.do(func() {
						if gn := h.w.presentedNode("root/grid"); gn != nil && gn.list != nil && gn.list.grid != nil {
							gridSt = gn.list.grid.state
						}
					})
					if gridSt == nil || !gridSt.editing || gridSt.focusKey != "0" {
						t.Fatalf("expected active grid editing state before failure: %+v", gridSt)
					}

					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						showDest = true
						failBuild = true
						h.w.invalidate(root)
					})
					if len(h.Errors()) == 0 {
						t.Fatal("expected build error on failed grid focus build")
					}
					if !gridSt.editing || gridSt.focusKey != "0" || gridSt.focusIndex != 0 {
						t.Fatalf("failed build-time focus mutated grid state: %+v", gridSt)
					}

					errCount := len(h.Errors())
					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						failBuild = false
						h.w.invalidate(root)
					})
					if got := h.Errors(); len(got) != errCount {
						t.Fatalf("unexpected errors on grid commit: %v", got[errCount:])
					}
					if gridSt.editing {
						t.Fatalf("committed build-time focus out of grid left grid.editing=true: %+v", gridSt)
					}
				})
			}
		})

		t.Run("tabCloseAndTextFieldEditKind", func(t *testing.T) {
			for _, mode := range truthIsolationVerifyModes {
				t.Run(mode.name, func(t *testing.T) {
					verify := mode.verify
					if !verify {
						t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					}
					var destRef Ref
					showDest := false
					failBuild := false
					text := "hello"
					root := newView(func(cx *Cx) Element {
						d := Div().ID("root").Column().Size(320).Child(
							TextField("tf", text).OnChange(func(cx *Cx, s string) { text = s }),
						)
						if showDest {
							d.Child(Button("dest", "Dest").Ref(&destRef))
						}
						if failBuild {
							d.Child(Div().ID("dest"))
						}
						return d
					})
					h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: verify})
					defer h.Close()
					noErrors(t, h)

					h.Focus("root/tf")
					h.Type("x")
					noErrors(t, h)

					wantTabClose := tabCloseRecord{tabsID: "root/tf", tabID: "root/tf/t1"}
					var beforeEditKind editKind
					h.do(func() {
						h.w.tabClose = wantTabClose
						if st := h.w.states["root/tf"]; st != nil && st.edit != nil {
							beforeEditKind = st.edit.lastKind
						}
					})
					if beforeEditKind == editNone {
						t.Fatal("expected non-empty TextField edit.lastKind after typing")
					}

					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						showDest = true
						failBuild = true
						h.w.invalidate(root)
					})
					if len(h.Errors()) == 0 {
						t.Fatal("expected build error on failed TextField/tabClose focus build")
					}
					h.do(func() {
						if h.w.tabClose != wantTabClose {
							t.Errorf("failed build-time focus cleared tabClose: got %+v want %+v", h.w.tabClose, wantTabClose)
						}
						if st := h.w.states["root/tf"]; st == nil || st.edit == nil || st.edit.lastKind != beforeEditKind {
							t.Errorf("failed build-time focus cleared edit.lastKind: got %+v want %v", st, beforeEditKind)
						}
					})

					errCount := len(h.Errors())
					h.do(func() {
						destRef.Focus(&Cx{w: h.w, view: root})
						failBuild = false
						h.w.invalidate(root)
					})
					if got := h.Errors(); len(got) != errCount {
						t.Fatalf("unexpected errors on tabClose/TextField commit: %v", got[errCount:])
					}
					h.do(func() {
						if h.w.tabClose != (tabCloseRecord{}) {
							t.Errorf("committed focus move did not clear tabClose: %+v", h.w.tabClose)
						}
						if st := h.w.states["root/tf"]; st == nil || st.edit == nil || st.edit.lastKind != editNone {
							t.Errorf("committed focus move did not clear edit.lastKind: %+v", st)
						}
					})
				})
			}
		})
	})

	t.Run("BuildFocusThenInterPassFocusAndFailureStyleDirtyAndScheduling", func(t *testing.T) {
		cases := []struct {
			name        string
			buildTarget string
			interPass   func(cx *Cx)
			wantFocus   string
			wantDirty   []string
			wantBgB     Color
			wantBgC     Color
		}{
			{
				name:        "crossTarget",
				buildTarget: "root/boxes/b",
				interPass:   func(cx *Cx) { cx.Focus("root/boxes/c") },
				wantFocus:   "root/boxes/c",
				wantDirty:   []string{"root/boxes/a", "root/boxes/c"},
				wantBgB:     base,
				wantBgC:     foc,
			},
			{
				name:        "sameTargetNonKeyboardEarlyReturn",
				buildTarget: "root/boxes/b",
				interPass:   func(cx *Cx) { cx.w.setFocus("root/boxes/b", false) },
				wantFocus:   "root/boxes/b",
				wantDirty:   []string{"root/boxes/a", "root/boxes/b"},
				wantBgB:     foc,
				wantBgC:     base,
			},
			{
				name:        "clearFocusSameEmptyTarget",
				buildTarget: "",
				interPass:   func(cx *Cx) { cx.Focus("") },
				wantFocus:   "",
				wantDirty:   []string{"root/boxes/a"},
				wantBgB:     base,
				wantBgC:     base,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
						if !verify {
							t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
						}
						var sizerW float32 = 40
						moveInPass0 := false
						failPass1 := false
						interPassRan := false

						boxesView := newView(func(cx *Cx) Element {
							if moveInPass0 {
								moveInPass0 = false
								cx.w.setFocusCore(tc.buildTarget, false, true)
							}
							return Div().ID("boxes").Column().Child(
								Div().ID("a").Size(30).Focusable().Background(base).
									FocusStyle(func(s *Style) { s.Background(foc) }),
								Div().ID("b").Size(30).Focusable().Background(base).
									FocusStyle(func(s *Style) { s.Background(foc) }),
								Div().ID("c").Size(30).Focusable().Background(base).
									FocusStyle(func(s *Style) { s.Background(foc) }),
							)
						})
						// Use an Observed view with zero inter-pass invalidations so
						// needsAfterFail relies strictly on noteCandidateFocusMutation's
						// notePairedMarkDirty(); attach the failing paint Canvas only on
						// the candidate build so Frame 0 remains color-safe for tryPaintFrame.
						sizerView := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
							d := Div().ID("sizerWrap").Column().Child(
								Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
									if sz.Width == 80 && !interPassRan {
										interPassRan = true
										tc.interPass(cx)
									}
								}),
							)
							if failPass1 {
								d.Child(Canvas(func(*Painter) {
									if failPass1 && interPassRan {
										failPass1 = false
										panic("fail pass 1 after inter-pass handoff")
									}
								}).ID("fault").Size(10))
							}
							return d
						})}
						root := newView(func(cx *Cx) Element {
							return Div().ID("root").Column().Size(240).Child(
								Embed(sizerView),
								Embed(boxesView),
							)
						})
						h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: verify})
						defer h.Close()
						noErrors(t, h)

						h.Focus("root/boxes/a")
						noErrors(t, h)
						expectBg(t, h, "root/boxes/a", foc)

						var (
							buildErr       error
							focusAfterFail string
							needsAfterFail bool
							missingDirty   []string
							repainted      bool
						)
						h.do(func() {
							sizerW = 80
							moveInPass0 = true
							failPass1 = true
							h.w.invalidate(sizerView)
							h.w.invalidate(boxesView)
							h.w.needsFrame = false
							_, buildErr = h.w.buildFrame()
							focusAfterFail = h.w.focus
							needsAfterFail = h.w.needsFrame
							for _, id := range tc.wantDirty {
								if h.w.styleDirty[id] == 0 {
									missingDirty = append(missingDirty, id)
								}
							}
							if !verify {
								h.w.views[sizerView].dirty = false
								h.w.views[boxesView].dirty = false
								h.w.repaintBlocked = false
								h.w.focusAsked = ""
								h.w.revealFocus = false
								h.w.scrollCommands = nil
								h.w.needsFrame = false
								h.w.markPaintState("")
								h.w.produceFrame(true)
								repainted = h.w.presented != nil && h.w.presented.repainted
							}
						})
						if !interPassRan {
							t.Fatal("inter-pass focus handoff did not run")
						}
						if buildErr == nil || !strings.Contains(buildErr.Error(), "fail pass 1") {
							t.Fatalf("expected pass 1 failure error, got %v", buildErr)
						}
						if focusAfterFail != tc.wantFocus {
							t.Fatalf("focus after pass 1 failure = %q, want %q", focusAfterFail, tc.wantFocus)
						}
						if len(missingDirty) != 0 {
							t.Fatalf("inter-pass focus handoff missed committed styleDirty for %v", missingDirty)
						}
						if !needsAfterFail {
							t.Fatal("inter-pass focus handoff dropped needsFrame on pass 1 failure")
						}
						if !verify && !repainted {
							t.Fatal("expected tryPaintFrame to repaint focus styles after failure")
						}
						expectBg(t, h, "root/boxes/a", base)
						expectBg(t, h, "root/boxes/b", tc.wantBgB)
						expectBg(t, h, "root/boxes/c", tc.wantBgC)
					})
				}
			})
		}
	})

	t.Run("BuildTimeDismissIsolatedFromInterPassDismissAndDedupedOnCommit", func(t *testing.T) {
		for _, failPass1 := range []bool{true, false} {
			name := "pass1CommitDedupesSingleDismiss"
			if failPass1 {
				name = "pass1FailurePreservesInterPassDismiss"
			}
			t.Run(name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
						if !verify {
							t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
						}
						var out1Ref Ref
						attachOut1Ref := false
						var sizerW float32 = 40
						popupOpen := true
						dismissCount := 0
						interPassRan := false
						triggerFail := false
						sawBuildFocusOut1 := false
						sawCleanDismissed := false

						faultView := newView(func(cx *Cx) Element {
							if triggerFail && interPassRan {
								triggerFail = false
								panic("fail pass 1 after inter-pass dismiss")
							}
							return Div().ID("fault").Size(10)
						})
						sizerView := newView(func(cx *Cx) Element {
							return Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
								if sz.Width == 80 && !interPassRan {
									interPassRan = true
									sawBuildFocusOut1 = cx.w.focus == "root/out1"
									sawCleanDismissed = cx.w.dismissedIn != cx.w.presented || len(cx.w.dismissed) == 0
									cx.Focus("root/out2")
									if triggerFail {
										cx.w.invalidate(faultView)
									}
								}
							})
						})
						root := newView(func(cx *Cx) Element {
							out1 := Div().ID("out1").Size(30).Focusable()
							if attachOut1Ref {
								out1.Ref(&out1Ref)
							}
							d := Div().ID("root").Column().Size(260).Child(
								Embed(sizerView),
								out1,
								Div().ID("out2").Size(30).Focusable(),
								Embed(faultView),
							)
							if popupOpen {
								pop := Anchored(
									Div().ID("popup-body").Size(80).Child(
										Div().ID("pbtn").Size(30).Focusable(),
									),
								).OnDismiss(func(cx *Cx) {
									dismissCount++
									popupOpen = false
									cx.Notify()
								})
								d.Child(Div().ID("anchor").Size(20).Child(pop))
							}
							return d
						})
						h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 240, verifyIncremental: verify})
						defer h.Close()
						noErrors(t, h)

						h.Focus("root/anchor/popup-body/pbtn")
						noErrors(t, h)

						var dismissAfterQueue int
						h.do(func() {
							// out1Ref is not attached in Frame 0, so Focus queues refAsk.focus
							// without dismissing the popup synchronously before the build.
							out1Ref.Focus(&Cx{w: h.w, view: root})
							dismissAfterQueue = dismissCount
							attachOut1Ref = true
							sizerW = 80
							triggerFail = failPass1
							h.w.invalidate(root)
							h.w.invalidate(sizerView)
						})
						h.Settle()

						if dismissAfterQueue != 0 {
							t.Fatalf("unattached out1Ref.Focus dismissed popup synchronously: count=%d", dismissAfterQueue)
						}
						if !interPassRan {
							t.Fatal("inter-pass OnSizeChange did not run")
						}
						if !sawBuildFocusOut1 {
							t.Fatal("build-time attachRef did not move focus to root/out1 before OnSizeChange")
						}
						if !sawCleanDismissed {
							t.Fatal("build-time enqueueOrRunDismiss polluted committed w.dismissed before OnSizeChange")
						}
						if failPass1 {
							if len(h.Errors()) == 0 {
								t.Fatal("expected pass 1 failure error")
							}
						} else {
							noErrors(t, h)
						}
						if dismissCount != 1 {
							t.Fatalf("popup OnDismiss count = %d, want 1", dismissCount)
						}
					})
				}
			})
		}
	})

	t.Run("ModalBlockedFocusWantRolledBackOnBuildFailure", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
				if !verify {
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				}
				var behindRef Ref
				attachBehindRef := false
				failBuild := false
				sawWantDuringBuild := false
				var h *Headless
				root := newView(func(cx *Cx) Element {
					behind := Div().ID("behind").Size(40).Focusable()
					if attachBehindRef {
						behind.Ref(&behindRef)
					}
					d := Div().ID("root").Column().Size(320).Child(
						behind,
						Dialog("dlg").Title("Modal").Cancel("Close", nil),
					)
					if failBuild {
						d.Child(Canvas(func(*Painter) {
							if h.w.focusWant == "root/behind" {
								sawWantDuringBuild = true
							}
							panic("fail after modal-blocked focusWant")
						}).ID("fault").Size(10))
					}
					return d
				})
				h = NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)

				var genAfterFailure uint64
				h.do(func() {
					// behindRef is not yet attached in Frame 0, so Focus queues
					// refAsk.focus; attachRef will run during build while Frame 0's
					// modal blocks root/behind and writes w.focusWant.
					behindRef.Focus(&Cx{w: h.w, view: root})
					attachBehindRef = true
					failBuild = true
					h.w.invalidate(root)
				})
				if len(h.Errors()) == 0 {
					t.Fatal("expected build failure after modal-blocked Ref.Focus")
				}
				if !sawWantDuringBuild {
					t.Fatal("build-time attachRef did not write modal-blocked w.focusWant")
				}
				h.do(func() {
					genAfterFailure = h.w.gen
					if h.w.focusWant != "" {
						t.Errorf("failed build leaked modal-blocked focusWant=%q", h.w.focusWant)
					}
					if h.w.needsFrame {
						t.Error("failed modal-blocked build-time focus left needsFrame=true")
					}
				})
				h.Settle()
				h.do(func() {
					if h.w.gen != genAfterFailure {
						t.Errorf("idle spin after failed modal-blocked focusWant: gen %d -> %d", genAfterFailure, h.w.gen)
					}
				})
			})
		}
	})

	t.Run("InterPassCanvasValueRepaintZeroExtraFrame", func(t *testing.T) {
		for _, withColorTarget := range []bool{true, false} {
			name := "canvasOnlyValue"
			if withColorTarget {
				name = "canvasWithColorTarget"
			}
			t.Run(name, func(t *testing.T) {
				var col Value[Color]
				col.Set(base)
				var sizerW float32 = 40
				updated := false
				var painted Color

				v := newView(func(cx *Cx) Element {
					d := Div().ID("root").Column().Size(200).Child(
						Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
							if sz.Width == 80 && !updated {
								updated = true
								col.Set(foc)
							}
						}),
						Canvas(func(p *Painter) {
							painted = col.Get(p)
							p.FillRect(0, 0, 20, 20, painted)
						}).ID("cv").Size(20),
					)
					if withColorTarget {
						d.Child(Div().ID("bound").Size(20).BackgroundFrom(&col))
					}
					return d
				})
				h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 180, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)

				before := frames(h)
				update(h, v, func() { sizerW = 80 })
				noErrors(t, h)

				if !updated {
					t.Fatal("inter-pass OnSizeChange did not update canvas Value")
				}
				if got := frames(h) - before; got != 1 {
					t.Fatalf("inter-pass canvas Value repaint built %d frames, want 1", got)
				}
				if painted != foc {
					t.Fatalf("canvas painted color = %v, want %v", painted, foc)
				}
			})
		}
	})
}
