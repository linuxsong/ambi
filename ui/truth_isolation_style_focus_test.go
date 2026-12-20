package ui

import (
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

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

func TestTruthIsolationSparseStyleWatch(t *testing.T) {
	base, hov, foc, act := RGB(0x202020), RGB(0x336699), RGB(0x228844), RGB(0x993355)

	t.Run("FailedCandidateAddedFocusStyleNoDirtyLeak", func(t *testing.T) {
		kinds := []struct {
			name       string
			canRepaint bool
			build      func() Element
		}{
			{"staticDiv", true, func() Element { return Div().ID("target").Size(40).Focusable().Background(base) }},
			{"staticImage", true, func() Element { return Image(testStaticRGBImage()).ID("target").Width(40).Height(40) }},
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
							activeNonNil = h.w.activeStyleWatches["root/target"] != nil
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
			{"Image", func() Element { return Image(testStaticRGBImage()).ID("target").Width(60).Height(30) }},
			{"Icon", func() Element { return Icon(IconCheck).ID("target").FontSize(16) }},
			{"StaticDiv", func() Element { return Div().ID("target").Width(60).Height(30).Background(base) }},
			{"StaticNonSelectableText", func() Element { return Text("plain").ID("target").Width(60).Height(30) }},
		}
		for _, tc := range replacements {
			t.Run(tc.name, func(t *testing.T) {
				for _, mode := range truthIsolationVerifyModes {
					t.Run(mode.name, func(t *testing.T) {
						verify := mode.verify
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
							st := h.w.states["root/target"]
							if st == nil || st.styleWatch == nil || h.w.activeStyleWatches["root/target"] != st {
								t.Errorf("expected committed styleWatch before replacement: st=%+v active=%v", st, h.w.activeStyleWatches)
							}
						})

						update(h, v, func() { replaced = true })
						noErrors(t, h)

						var genBefore uint64
						h.do(func() {
							genBefore = h.w.gen
							if st := h.w.states["root/target"]; st != nil && st.styleWatch != nil {
								t.Errorf("replacement %s kept stale styleWatch: %+v", tc.name, st.styleWatch)
							}
							if h.w.activeStyleWatches["root/target"] != nil {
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
				var sizerW float32 = 40
				addHover := false
				sawPass0Watch := false
				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && addHover {
							if tx := cx.w.frameTx; tx != nil && tx.pendingStyleWatch["root/memo"] != nil {
								sawPass0Watch = true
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
					if h.w.activeStyleWatches["root/memo"] != nil {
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
								nb, ok := tx.pendingStyleWatch["root/box"]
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
					if h.w.activeStyleWatches["root/box"] != st {
						t.Error("activeStyleWatches missing restored watch")
					}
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
				var sizerW float32 = 40
				hasFocusStyle := true
				failPass1 := false
				focusedInInterPass := false

				boxView := newView(func(cx *Cx) Element {
					d := Div().ID("box").Size(50).Focusable().Background(base)
					if hasFocusStyle {
						d.FocusStyle(func(s *Style) { s.Background(foc) })
					}
					return d
				})
				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !hasFocusStyle {
							focusedInInterPass = true
							cx.Focus("root/box")
						}
					})
					fault := Canvas(func(*Painter) {
						if failPass1 && focusedInInterPass {
							failPass1 = false
							hasFocusStyle = true
							cx.w.invalidate(boxView)
							panic("fail pass 1 after inter-pass focus")
						}
					}).ID("fault").Size(10)
					return Div().ID("root").Column().Size(200).Child(sizer, Embed(boxView), fault)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 180, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				expectBg(t, h, "root/box", base)

				h.do(func() {
					sizerW = 80
					hasFocusStyle = false
					failPass1 = true
					h.w.invalidate(root)
					h.w.invalidate(boxView)
				})
				if !focusedInInterPass {
					t.Fatal("inter-pass focus did not run")
				}
				if errs := h.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), "fail pass 1") {
					t.Fatalf("expected pass 1 failure error, got %v", errs)
				}
				if got := h.Focused(); got != "root/box" {
					t.Fatalf("inter-pass focus lost after pass 1 failure: got %q, want root/box", got)
				}
				expectBg(t, h, "root/box", foc)
			})
		}
	})

	t.Run("NonInheritedFrameClearsRemovedAndCancelStateWatches", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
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
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p.X, Y: p.Y})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p.X, Y: p.Y, Clicks: 1})
					capturedState = h.w.states["root/act"]
					if capturedState == nil || capturedState.styleWatch == nil {
						t.Errorf("expected active styleWatch on captured act node: %+v", capturedState)
					}
				})

				// Removing both controls in a root rebuild produces a non-inherited frame
				// while simultaneously dropping focus and cancelling pressed capture.
				update(h, v, func() { showControls = false })
				noErrors(t, h)

				h.do(func() {
					if h.w.presented.inherited {
						t.Error("expected non-inherited full build frame")
					}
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
			})
		}
	})

	t.Run("DirectBuildFrameWithoutCommitNoLeak", func(t *testing.T) {
		for _, mode := range truthIsolationVerifyModes {
			t.Run(mode.name, func(t *testing.T) {
				verify := mode.verify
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
					if h.w.frameTxScratch.styleCommitPending || len(h.w.frameTxScratch.pendingStyleWatch) != 0 {
						t.Errorf("frameTxScratch not reset after commit: pending=%v watches=%v",
							h.w.frameTxScratch.styleCommitPending, h.w.frameTxScratch.pendingStyleWatch)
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
						h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonRight, X: p.X, Y: p.Y, Clicks: 1})
						h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, Button: platform.ButtonRight, X: p.X, Y: p.Y})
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
				var refB Ref
				var sizerW float32 = 40
				failPass1 := false
				moveAgainInPass1 := false
				interPassRan := false

				root := newView(func(cx *Cx) Element {
					sizer := Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !interPassRan {
							interPassRan = true
							cx.Focus("root/c")
						}
					})
					d := Div().ID("root").Column().Size(240).Child(
						sizer,
						Div().ID("a").Size(30).Focusable(),
						Div().ID("b").Size(30).Focusable().Ref(&refB),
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

				// Pass 0 moves focus in build via refB -> root/b; OnSizeChange legitimately
				// calls cx.Focus("root/c"); Pass 1 mutates focus to root/d then fails.
				// Rollback must restore to the inter-pass baseline root/c (not root/a or root/d).
				h.do(func() {
					sizerW = 80
					failPass1 = true
					moveAgainInPass1 = true
					h.w.invalidate(root)
					refB.Focus(&Cx{w: h.w, view: root})
				})
				if !interPassRan {
					t.Fatal("inter-pass cx.Focus did not run")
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
			var sizerW float32 = 40
			triggered := false
			v := &observedTestView{viewFunc: newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Size(200).Child(
					Div().ID("sizer").Width(sizerW).Height(20).OnSizeChange(func(cx *Cx, sz Size) {
						if sz.Width == 80 && !triggered {
							triggered = true
							// Standalone non-dirty-set markDirty inside an Observed view
							// must survive w.needsFrame restoration in buildFrameWithFallback.
							cx.w.markDirty()
						}
					}),
				)
			})}
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 160, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			var needsAfterBuild bool
			var buildErr error
			h.do(func() {
				sizerW = 80
				h.w.invalidate(v)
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
			if !needsAfterBuild {
				t.Fatal("finishSuccessInterPass dropped standalone inter-pass markDirty request")
			}
			noErrors(t, h)
		})
	})
}
