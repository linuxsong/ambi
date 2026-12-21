//go:build ambi_metrics

package ui

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func drainFrameMetrics(h *Headless, recorder *metricsRecorder) []frameMetrics {
	var frames []frameMetrics
	h.do(func() { frames = recorder.Drain() })
	return frames
}

func oneFrameMetric(tb testing.TB, h *Headless, recorder *metricsRecorder) frameMetrics {
	tb.Helper()
	frames := drainFrameMetrics(h, recorder)
	if len(frames) != 1 || !frames[0].Produced || !frames[0].Committed {
		tb.Fatalf("want one produced and committed frame, got %+v", frames)
	}
	return frames[0]
}

// hitCandidates counts the nodes a hit test at p visits below n, and reports
// whether one is hit.
func hitCandidates(n *node, p Point) (count int, hit bool) {
	if !n.extent.contains(p) {
		return 0, false
	}
	count = 1
	visitChildren := true
	if len(n.children) > 0 &&
		(n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible) &&
		n.style.radii != ([4]float32{}) {
		visitChildren = n.hitInnerRounded(p)
	}
	if visitChildren {
		for _, ch := range slices.Backward(n.children) {
			c, h := hitCandidates(ch, p)
			if count += c; h {
				return count, true
			}
		}
	}
	return count, n.hitBy(p)
}

func TestFrameMetricsInputAttribution(t *testing.T) {
	var counts [2]frameMetrics
	for i, verify := range []bool{false, true} {
		func() {
			root := largeTreeHoverView(30)
			h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)
			points := hoverBenchmarkPoints(t, h, "col/r%d/button")
			var recorder *metricsRecorder
			var candidates int
			h.do(func() {
				recorder = h.w.enableMetrics()
				candidates, _ = hitCandidates(h.w.presented.root, points[0])
			})
			h.do(func() {
				p := points[0]
				h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: p.X, Y: p.Y})
				h.w.invalidate(root) // force an ordinary frame even after paint-only hover is optimized
				h.w.produceFrame(true)
			})
			noErrors(t, h)
			m := oneFrameMetric(t, h, recorder)
			if m.HitTests != 2 || m.HitCandidates != 2*candidates {
				t.Fatalf("input and commit hits were not counted exactly once: %+v, candidates per hit %d", m, candidates)
			}
			if m.Built == 0 || m.Reused == 0 || m.BuildPasses != 1 || m.Computes != 1 ||
				m.Placed == 0 || m.Summarized == 0 || m.Painted == 0 || m.SemanticNodes == 0 || m.SemanticsBuilds != 1 || m.LayoutSlots == 0 {
				t.Fatalf("ordinary frame omitted baseline work: %+v", m)
			}
			if m.InputHitTestTime <= 0 || m.HitTestTime < m.InputHitTestTime ||
				m.HitTestTime > m.FrameTime+m.InputHitTestTime {
				t.Fatalf("hit timing attribution is inconsistent: %+v", m)
			}
			counts[i] = m
			counts[i].FrameTime, counts[i].HitTestTime, counts[i].InputHitTestTime = 0, 0, 0
			counts[i].Phases = [phaseCount]time.Duration{}
			counts[i].AllocBytes, counts[i].AllocObjects, counts[i].GCCycle, counts[i].GCPauses = 0, 0, 0, 0
			// Pending input belongs to this frame only. A later rebuild has only
			// the commit's hover refresh, and cannot mutate the drained snapshot.
			before := m
			h.do(func() { h.w.markDirty() })
			noErrors(t, h)
			next := oneFrameMetric(t, h, recorder)
			if next.HitTests != 1 || next.HitCandidates != candidates || next.InputHitTestTime != 0 || m != before {
				t.Fatalf("pending hits leaked to another frame: before %+v, next %+v", m, next)
			}
		}()
	}
	if counts[0] != counts[1] {
		t.Fatalf("verification's full rebuild changed production counters: plain %+v, verify %+v", counts[0], counts[1])
	}
}

// TestFrameMetricsLivenessSweep checks the ledger liveness (ADR-016 §6.1,
// 2.3d): commit judges only the entries that may have left the window, so a
// kept subtree costs it nothing however large, and a removed one is still
// released.
func TestFrameMetricsLivenessSweep(t *testing.T) {
	const n = 40
	show := true
	var grands []View
	for i := range n {
		grands = append(grands, newView(func(cx *Cx) Element {
			return Button(fmt.Sprintf("b%d", i), "Nested")
		}))
	}
	child := newView(func(cx *Cx) Element {
		d := Div().ID("leaving").Child(Button("button", "Leaving"))
		for _, g := range grands {
			d.Child(Embed(g))
		}
		return d
	})
	root := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Child(Button("stay", "Stay"))
		if show {
			d.Child(Embed(child))
		}
		return d
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var recorder *metricsRecorder
	var states, views int
	h.do(func() {
		recorder = h.w.enableMetrics()
		for _, v := range append([]View{root, child}, grands...) {
			h.w.invalidate(v)
		}
	})
	noErrors(t, h)
	if m := oneFrameMetric(t, h, recorder); m.CommitStates != 0 || m.CommitViews != 0 {
		t.Fatalf("frame seeing every entry judged some: %+v", m)
	}
	// The kept child's views and states are not seen: commit judges the
	// last frame's entries and the replaced root build's. The first frame
	// keeping the child judges the subtree the last frame saw; the next
	// ones not.
	for i := range 2 {
		h.do(func() {
			states, views = len(h.w.states), len(h.w.views)
			h.w.invalidate(root)
		})
		noErrors(t, h)
		m := oneFrameMetric(t, h, recorder)
		if m.Reused == 0 || i == 1 && (m.CommitStates > 8 || m.CommitViews > 4) {
			t.Fatalf("frame keeping a view judged its subtree: %+v", m)
		}
		h.do(func() {
			if len(h.w.states) != states || len(h.w.views) != views {
				t.Fatalf("kept views or states were released: %d views, %d states (before %d, %d)",
					len(h.w.views), len(h.w.states), views, states)
			}
		})
	}
	h.do(func() {
		show = false
		h.w.invalidate(root)
	})
	noErrors(t, h)
	if m := oneFrameMetric(t, h, recorder); m.CommitViews < n+1 || m.CommitStates < n+1 {
		t.Fatalf("frame removing a view did not judge its subtree: %+v", m)
	}
	h.do(func() {
		if h.w.views[child] != nil || len(h.w.views) != views-n-1 || len(h.w.states) > states-n-1 {
			t.Errorf("removed views or their states survived: %d views, %d states (before %d, %d)",
				len(h.w.views), len(h.w.states), views, states)
		}
	})
}

// A view rendered during a pass that kept it makes the frame build once more
// without keeping; frames keeping clean views build once.
func TestFrameMetricsKeptViewRestart(t *testing.T) {
	label, poke := 0, false
	kept := newView(func(cx *Cx) Element { return Text(fmt.Sprint(label)).ID("label") })
	poker := newView(func(cx *Cx) Element {
		if poke {
			poke = false
			label++
			cx.w.invalidate(kept)
		}
		return Text("poker")
	})
	count := 0
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Text(fmt.Sprint(count)), Embed(kept), Embed(poker))
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	for _, restart := range []bool{false, false, true, false} {
		h.do(func() {
			poke = restart
			count++
			h.w.invalidate(root)
			if restart {
				h.w.invalidate(poker)
			}
		})
		noErrors(t, h)
		m := oneFrameMetric(t, h, recorder)
		if want := map[bool]int{false: 0, true: 1}[restart]; m.Restarts != want || m.BuildPasses != 1+want {
			t.Fatalf("restart=%v: %d restarts in %d passes", restart, m.Restarts, m.BuildPasses)
		}
		h.do(func() {
			if n := h.w.presented.byID.get("root/label"); n == nil || n.text != fmt.Sprint(label) {
				t.Fatalf("restart=%v: the frame shows %v, want label %d", restart, n, label)
			}
		})
	}
}

func TestFrameMetricsIndicatorRepaint(t *testing.T) {
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(Button("button", "Button"), Text("cached paragraph").ID("text"), Spinner())
	})
	h := NewHeadless(root, HeadlessOptions{ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics(); h.w.markDirty() })
	noErrors(t, h)
	full := oneFrameMetric(t, h, recorder)
	// Every state and view was seen, so the liveness sweep is skipped; the
	// rebuilt root view's components are still committed.
	if full.Repainted || full.Built == 0 || full.Computes != 1 || full.BuildPasses != 1 ||
		full.CommitStates != 0 || full.CommitViews != 0 || full.CommitComponentViews == 0 {
		t.Fatalf("normal frame did not record construction and lifecycle work: %+v", full)
	}
	type snapshot struct {
		up       *nodeSlot
		children []*node
		build    *nodeBuild
		frame    nodeFrame
	}
	before := map[*node]snapshot{}
	var old *frame
	h.do(func() {
		old = h.w.presented
		for _, n := range frameNodes(old) {
			f := n.nodeFrame
			f.hits = slices.Clone(f.hits)
			before[n] = snapshot{n.up, slices.Clone(n.children), n.nodeBuild, f}
		}
	})
	oldScene := old.scene.Clone()
	h.Advance(100 * time.Millisecond)
	noErrors(t, h)
	repaint := oneFrameMetric(t, h, recorder)
	if !repaint.Repainted || repaint.Painted == 0 || repaint.OutputCommands == 0 ||
		repaint.Built != 0 || repaint.Reused != 0 || repaint.BuildPasses != 0 || repaint.Computes != 0 ||
		repaint.Placed != 0 || repaint.Summarized != 0 || repaint.SemanticNodes != 0 || repaint.SemanticsBuilds != 0 || repaint.LayoutSlots != 0 ||
		repaint.CommitStates != 0 || repaint.CommitViews != 0 || repaint.CommitComponentViews != 0 ||
		repaint.CommitComponents != 0 || repaint.CommitKeyed != 0 {
		t.Fatalf("indicator repaint ran full-frame phases or failed to count painting: %+v", repaint)
	}
	h.do(func() {
		f := h.w.presented
		if f == old || f.root != old.root || !reflect.DeepEqual(old.scene, oldScene) {
			t.Error("repaint did not preserve the previous frame and its scene")
		}
		for n, want := range before {
			if n.up != want.up || !sameSnapshotSlice(n.children, want.children) ||
				n.nodeBuild != want.build || !reflect.DeepEqual(n.nodeFrame, want.frame) {
				t.Errorf("metrics or repaint mutated old node %q", n.id)
			}
		}
		if repaint.OutputQuads != len(f.scene.Quads) || repaint.OutputGlyphs != len(f.scene.Glyphs) ||
			repaint.OutputShadows != len(f.scene.Shadows) || repaint.OutputImages != len(f.scene.Images) ||
			repaint.OutputMasks != len(f.scene.Masks)+len(f.scene.GradMasks) || repaint.OutputLayers != len(f.scene.Layers) ||
			repaint.OutputClips != len(f.scene.Clips) || repaint.OutputCommands != len(f.scene.Cmds) {
			t.Error("output metrics do not describe the committed scene")
		}
	})
}

// BenchmarkDiagnosticFrameMetrics is a separate instrumented run. Its custom
// metrics explain work per frame; its ns/op is not a headline timing result.
func BenchmarkDiagnosticFrameMetrics(b *testing.B) {
	for _, count := range []int{300, 3000, 30000} {
		b.Run(fmt.Sprintf("LargeTreeHover/%d", count), func(b *testing.B) {
			benchmarkDiagnosticFrames(b, largeTreeHoverView(count), "col/r%d/button", false)
		})
	}
	for _, count := range []int{10000, 100000} {
		b.Run(fmt.Sprintf("ListHover/%d", count), func(b *testing.B) {
			benchmarkDiagnosticFrames(b, listHoverView(count), "list/%d/button", false)
		})
	}
	b.Run("LargeTreeHoverTransition/3000", func(b *testing.B) {
		benchmarkDiagnosticFrames(b, largeTreeHoverView(3000), "col/r%d/button", true)
	})
}

func benchmarkDiagnosticFrames(b *testing.B, root View, pattern string, transition bool) {
	h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600, ManualClock: transition})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	points := hoverBenchmarkPoints(b, h, pattern)
	var recorder *metricsRecorder
	h.do(func() { recorder = h.w.enableMetrics() })
	renders := h.Renders()
	var samples []frameMetrics
	b.ResetTimer()
	for i := range b.N {
		if transition {
			if i%12 == 0 {
				h.Advance(200 * time.Millisecond)
				p := points[(i/12)%len(points)]
				h.HoverAt(p.X, p.Y)
				if !h.Animating() {
					b.Fatal("default button color transition did not start")
				}
				drainFrameMetrics(h, recorder) // exclude transition preparation
			}
			h.Advance(8 * time.Millisecond)
		} else {
			p := points[i%len(points)]
			h.HoverAt(p.X, p.Y)
		}
		samples = append(samples, oneFrameMetric(b, h, recorder))
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	if got := h.Renders(); got != renders {
		b.Fatalf("input-only diagnostic rendered views: %d -> %d", renders, got)
	}
	reportFrameMetrics(b, samples)
}

func reportFrameMetrics(b *testing.B, frames []frameMetrics) {
	var hit, elapsed time.Duration
	sums := map[string]int{"produced": 0, "committed": 0, "repainted": 0}
	for _, m := range frames {
		if m.Produced {
			sums["produced"]++
		}
		if m.Committed {
			sums["committed"]++
		}
		if m.Repainted {
			sums["repainted"]++
		}
		for name, value := range map[string]int{
			// Phase visits, not distinct nodes: a node can contribute once
			// during construction and again during each later phase.
			"visited": m.Built + m.Reused + m.Placed + m.Summarized + m.Painted + m.SemanticNodes,
			"built":   m.Built, "reused": m.Reused, "placed": m.Placed, "summarized": m.Summarized,
			"place-skipped": m.PlaceSkipped, "rechecked": m.Rechecked,
			"painted": m.Painted, "semantic-nodes": m.SemanticNodes, "semantic-builds": m.SemanticsBuilds, "computes": m.Computes, "build-passes": m.BuildPasses,
			"hit-candidates": m.HitCandidates, "hit-tests": m.HitTests, "commit-states": m.CommitStates,
			"commit-views": m.CommitViews, "commit-component-views": m.CommitComponentViews,
			"commit-components": m.CommitComponents, "commit-keyed": m.CommitKeyed, "layout-slots": m.LayoutSlots,
			"quads": m.OutputQuads, "glyphs": m.OutputGlyphs, "shadows": m.OutputShadows,
			"images": m.OutputImages, "masks": m.OutputMasks, "layers": m.OutputLayers,
			"clips": m.OutputClips, "commands": m.OutputCommands,
		} {
			sums[name] += value
		}
		hit += m.HitTestTime
		elapsed += m.FrameTime + m.InputHitTestTime
	}
	for name, sum := range sums {
		b.ReportMetric(float64(sum)/float64(len(frames)), name+"/frame")
	}
	if elapsed > 0 {
		b.ReportMetric(100*float64(hit)/float64(elapsed), "hit-%")
	}
}

// Summaries are computed for the new nodes only, and place keeps the other
// rows without visiting them: changing one row of many builds and summarizes
// as many nodes whatever the number of rows. The root view is kept, so the
// row is rebuilt on a path copy and the other rows are not visited. An earlier
// check that the other rows were reused only held because the first place's
// scroller geometry writes rebuilt the root view on this frame (D3592, D3660).
func TestFrameMetricsSummariesScale(t *testing.T) {
	summarized := func(count int) (built, summarized int) {
		tick := 0
		rows := make([]*viewFunc, count)
		for i := range rows {
			rows[i] = newView(func(cx *Cx) Element {
				label := fmt.Sprint("row ", i)
				if i == 5 {
					label = fmt.Sprint("tick ", tick)
				}
				return Div().ID(fmt.Sprint("r", i)).Row().Gap(8).
					Child(Button(fmt.Sprint("b", i), label)).Child(Text(fmt.Sprint(i * 7)))
			})
		}
		root := newView(func(cx *Cx) Element {
			col := Div().ID("col").Column().Gap(2).OverflowYScroll().Grow(1)
			for _, row := range rows {
				col.Child(Embed(row))
			}
			return Div().Column().Child(col)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 800, Height: 600, ManualClock: true})
		defer h.Close()
		noErrors(t, h)
		var recorder *metricsRecorder
		h.do(func() { recorder = h.w.enableMetrics() })
		h.do(func() { tick++; h.w.invalidate(rows[5]) })
		noErrors(t, h)
		m := oneFrameMetric(t, h, recorder)
		if m.PlaceSkipped != count-1 || m.Rechecked != 0 {
			t.Fatalf("%d rows: place kept %d rows and checked %d", count, m.PlaceSkipped, m.Rechecked)
		}
		return m.Built, m.Summarized
	}
	smallBuilt, small := summarized(300)
	largeBuilt, large := summarized(3000)
	t.Logf("built %d and %d nodes, summarized %d and %d", smallBuilt, largeBuilt, small, large)
	if smallBuilt != largeBuilt || smallBuilt > 10 {
		t.Fatalf("built %d nodes for 300 rows and %d for 3000", smallBuilt, largeBuilt)
	}
	if small != large || small > 10 {
		t.Fatalf("summarized %d nodes for 300 rows and %d for 3000", small, large)
	}
}
