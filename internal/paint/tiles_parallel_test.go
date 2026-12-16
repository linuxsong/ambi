package paint

import (
	"bytes"
	"image"
	"math"
	"math/rand/v2"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"
)

type tileTraceEvent struct {
	i     int
	at    image.Point
	pix   []byte
	todo  int
	bytes int
	fixed int
}

func makeDenseGridTestShape(nWave int, x0, y0, width, height float64) *Shape {
	p := new(Path)
	for i := range nWave {
		x := float32(x0 + width*float64(i)/float64(max(1, nWave-1)))
		y := float32(y0 + height*0.5 + math.Sin(float64(i)*0.7)*(height*0.42))
		if i == 0 {
			p.MoveTo(x, y)
		} else {
			p.LineTo(x, y)
		}
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 3.5, Join: JoinRound, Cap: CapRound},
	}
	s, ok := op.Shape()
	if !ok {
		panic("failed to build dense test shape")
	}
	return s
}

// makeExactEdgeGridShape builds a non-zero shape whose unionGrid has exactly
// targetEdges active edges across multiple tiles in rect (0,0)-(256,256).
func makeExactEdgeGridShape(targetEdges int) (*Shape, image.Rectangle) {
	// Each narrow triangle contributes 2 vertical/slanted edges spanning [10, 246].
	// Add a tiny closing horizontal base so each polygon gives exactly 2 non-horizontal edges.
	// If targetEdges is odd, one polygon has 1 horizontal edge and 3 non-horizontal edges.
	r := image.Rect(0, 0, 256, 256)
	s := &Shape{}
	if targetEdges <= 0 {
		return s, r
	}
	pairCount := targetEdges / 2
	if targetEdges%2 == 1 && pairCount > 0 {
		pairCount--
	}
	for k := range pairCount {
		x := 8.0 + 230.0*float64(k)/float64(max(1, pairCount))
		s.add(Pt{x, 10}, Pt{x + 0.4, 10}, Pt{x + 0.2, 246})
	}
	if targetEdges%2 == 1 {
		// 3 non-horizontal edges (quad with horizontal top edge)
		s.add(Pt{4, 12}, Pt{8, 12}, Pt{9, 120}, Pt{5, 240})
	}
	return s, r
}

func recordTilesTrace(t *testing.T, s *Shape, r, drawRect image.Rectangle, clips [][]Pt) (int, []tileTraceEvent, int, int) {
	t.Helper()
	tl := NewTilesClipped(s, r, clips)
	var trace []tileTraceEvent
	n := tl.Draw(drawRect, func(i int, at image.Point, m *image.Alpha) {
		trace = append(trace, tileTraceEvent{
			i:     i,
			at:    at,
			pix:   slices.Clone(m.Pix),
			todo:  tl.todo,
			bytes: tl.Bytes(),
			fixed: tl.fixed,
		})
	})
	return n, trace, tl.Bytes(), tl.fixed
}

func TestTilesParallelMatchesSerialTrace(t *testing.T) {
	s := makeDenseGridTestShape(400, -17, -11, 310, 220)
	r := image.Rect(-20, -15, 297, 213) // negative origin & partial edge tiles

	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)

	tlProbe := NewTiles(s, r)
	if tlProbe.grid == nil || len(tlProbe.grid.edges) < minParallelEdges {
		t.Fatalf("expected grid with >= %d edges, got grid=%v", minParallelEdges, tlProbe.grid != nil)
	}
	tlProbe.Discard()

	serialN, serialTrace, serialBytes, serialFixed := recordTilesTrace(t, s, r, r, nil)
	if serialN < 10 {
		t.Fatalf("expected many rasterized tiles, got %d", serialN)
	}

	for _, procs := range []int{2, 4, 8} {
		runtime.GOMAXPROCS(procs)
		parN, parTrace, parBytes, parFixed := recordTilesTrace(t, s, r, r, nil)
		if parN != serialN || parBytes != serialBytes || parFixed != serialFixed || len(parTrace) != len(serialTrace) {
			t.Fatalf("procs=%d summary mismatch: n=%d/%d bytes=%d/%d fixed=%d/%d callbacks=%d/%d",
				procs, parN, serialN, parBytes, serialBytes, parFixed, serialFixed, len(parTrace), len(serialTrace))
		}
		for k := range serialTrace {
			a, b := serialTrace[k], parTrace[k]
			if a.i != b.i || a.at != b.at || a.todo != b.todo || a.bytes != b.bytes || a.fixed != b.fixed || !bytes.Equal(a.pix, b.pix) {
				t.Fatalf("procs=%d callback %d mismatch: serial=(i=%d at=%v todo=%d bytes=%d fixed=%d) par=(i=%d at=%v todo=%d bytes=%d fixed=%d)",
					procs, k, a.i, a.at, a.todo, a.bytes, a.fixed, b.i, b.at, b.todo, b.bytes, b.fixed)
			}
		}
	}

	// Verify blank touched tiles (sub-pixel thin slit / cancelling edges) do not increment
	// alphaHeader or invoke fn while still marking done and decrementing todo.
	blankShape := &Shape{}
	for k := range 700 {
		x := 8.0 + float64(k%40)
		blankShape.add(Pt{x, 8}, Pt{x + 0.5, 8}, Pt{x + 0.2, 56})
	}
	// Sub-pixel slit inside tile (col=1, row=0) touches the tile grid but produces all-zero alpha.
	blankShape.add(Pt{80.1, 20.1}, Pt{80.101, 20.1}, Pt{80.101, 20.101}, Pt{80.1, 20.101})
	blankRect := image.Rect(0, 0, 256, 128)
	runtime.GOMAXPROCS(1)
	snB, stB, sbB, sfB := recordTilesTrace(t, blankShape, blankRect, blankRect, nil)
	runtime.GOMAXPROCS(8)
	pnB, ptB, pbB, pfB := recordTilesTrace(t, blankShape, blankRect, blankRect, nil)
	if pnB != snB || pbB != sbB || pfB != sfB || len(ptB) != len(stB) {
		t.Fatalf("blank-tile parallel mismatch: n=%d/%d bytes=%d/%d len=%d/%d", pnB, snB, pbB, sbB, len(ptB), len(stB))
	}
	if len(ptB) >= pnB {
		t.Fatalf("expected at least one blank touched tile (callbacks=%d < rasterized=%d)", len(ptB), pnB)
	}
	for k := range stB {
		if stB[k].i != ptB[k].i || stB[k].at != ptB[k].at || stB[k].todo != ptB[k].todo ||
			stB[k].bytes != ptB[k].bytes || !bytes.Equal(stB[k].pix, ptB[k].pix) {
			t.Fatalf("blank-tile cb %d mismatch", k)
		}
	}
}

func TestTilesParallelBatchBoundary(t *testing.T) {
	// 16 x 9 grid = 144 tiles; construct a dense wave covering all 144 tiles so
	// arbitrary sub-rectangles expose exact cold tile counts 63, 64, 65, 127, 128, 129.
	p := new(Path)
	for row := range 9 {
		yBase := float64(row*TileSize + 32)
		for col := range 16 {
			x0 := float64(col*TileSize + 4)
			x1 := float64(col*TileSize + 60)
			for seg := range 8 {
				x := float32(x0 + (x1-x0)*float64(seg)/7.0)
				y := float32(yBase + 18*math.Sin(float64(seg)*1.3+float64(col)))
				if row == 0 && col == 0 && seg == 0 {
					p.MoveTo(x, y)
				} else {
					p.LineTo(x, y)
				}
			}
		}
	}
	op := Operation{
		Path:      p,
		Transform: Transform{Scale: 1},
		Tolerance: 0.25,
		Stroke:    &StrokeStyle{Width: 3, Join: JoinRound, Cap: CapRound},
	}
	s, ok := op.Shape()
	if !ok {
		t.Fatal("shape failed")
	}
	full := image.Rect(0, 0, 16*TileSize, 9*TileSize)

	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)

	for _, coldTarget := range []int{63, 64, 65, 127, 128, 129} {
		// Pre-warm exact number of tiles in the grid so remaining cold tiles == coldTarget,
		// interleaved with hot tiles across rows.
		drawSet := func(procs int, interleaved bool) (int, []tileTraceEvent, int) {
			runtime.GOMAXPROCS(procs)
			tl := NewTiles(s, full)
			if tl.grid == nil || len(tl.grid.edges) < minParallelEdges || tl.Touched() != 144 {
				t.Fatalf("expected 144-tile dense grid, got touched=%d grid=%v", tl.Touched(), tl.grid != nil)
			}
			hotTarget := tl.Touched() - coldTarget
			warmed := 0
			for idx := 0; idx < tl.Touched() && warmed < hotTarget; idx++ {
				if interleaved && idx%2 == 1 && (tl.Touched()-idx) > (hotTarget-warmed) {
					continue
				}
				k := idx / 16
				c := idx % 16
				tl.Draw(image.Rect(c*TileSize, k*TileSize, (c+1)*TileSize, (k+1)*TileSize), func(int, image.Point, *image.Alpha) {})
				warmed++
			}
			var trace []tileTraceEvent
			n := tl.Draw(full, func(i int, at image.Point, m *image.Alpha) {
				trace = append(trace, tileTraceEvent{
					i:     i,
					at:    at,
					pix:   slices.Clone(m.Pix),
					todo:  tl.todo,
					bytes: tl.Bytes(),
					fixed: tl.fixed,
				})
			})
			bytesAfter := tl.Bytes()
			tl.Discard()
			return n, trace, bytesAfter
		}

		for _, interleaved := range []bool{false, true} {
			sn, st, sb := drawSet(1, interleaved)
			pn, pt, pb := drawSet(8, interleaved)
			if sn != coldTarget || pn != coldTarget || sb != pb || len(st) != len(pt) {
				t.Fatalf("target=%d interleaved=%v mismatch: sn=%d pn=%d sb=%d pb=%d len=%d/%d",
					coldTarget, interleaved, sn, pn, sb, pb, len(st), len(pt))
			}
			for k := range st {
				if st[k].i != pt[k].i || st[k].at != pt[k].at || st[k].todo != pt[k].todo ||
					st[k].bytes != pt[k].bytes || !bytes.Equal(st[k].pix, pt[k].pix) {
					t.Fatalf("target=%d interleaved=%v cb %d mismatch", coldTarget, interleaved, k)
				}
			}
		}
		if coldTarget == 64 {
			runTailHot := func(procs int) (int, []tileTraceEvent, int) {
				runtime.GOMAXPROCS(procs)
				tl := NewTiles(s, full)
				for idx := 64; idx < tl.Touched(); idx++ {
					k, c := idx/16, idx%16
					tl.Draw(image.Rect(c*TileSize, k*TileSize, (c+1)*TileSize, (k+1)*TileSize), func(int, image.Point, *image.Alpha) {})
				}
				var tr []tileTraceEvent
				n := tl.Draw(full, func(i int, at image.Point, m *image.Alpha) {
					tr = append(tr, tileTraceEvent{i: i, at: at, pix: slices.Clone(m.Pix), todo: tl.todo, bytes: tl.Bytes(), fixed: tl.fixed})
				})
				b := tl.Bytes()
				tl.Discard()
				return n, tr, b
			}
			n1, tr1, b1 := runTailHot(1)
			n8, tr8, b8 := runTailHot(8)
			if n1 != 64 || n8 != 64 || b1 != b8 || len(tr1) != 144 || len(tr8) != 144 {
				t.Fatalf("tail-hot batch mismatch: n=%d/%d b=%d/%d len=%d/%d", n1, n8, b1, b8, len(tr1), len(tr8))
			}
			for k := range tr1 {
				if tr1[k].i != tr8[k].i || tr1[k].at != tr8[k].at || tr1[k].todo != tr8[k].todo ||
					tr1[k].bytes != tr8[k].bytes || !bytes.Equal(tr1[k].pix, tr8[k].pix) {
					t.Fatalf("tail-hot cb %d mismatch", k)
				}
			}
		}
	}
}

func isCallerWorkerFrame() bool {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		fr, more := frames.Next()
		if strings.Contains(fr.Function, "drawParallel") {
			return true
		}
		if !more {
			break
		}
	}
	return false
}

func TestTilesParallelPanicPrefix(t *testing.T) {
	s, r := makeExactEdgeGridShape(1400)
	// Ensure 16 touched tiles in 4x4 grid.
	probe := NewTiles(s, r)
	if probe.grid == nil || len(probe.grid.edges) < minParallelEdges || probe.Touched() < 8 {
		t.Fatalf("unexpected test grid: touched=%d", probe.Touched())
	}
	probe.Discard()

	runPanicCase := func(t *testing.T, procs int, fn func(tl *Tiles, seen *[]int) any) {
		t.Helper()
		prev := runtime.GOMAXPROCS(procs)
		defer runtime.GOMAXPROCS(prev)
		defer func() { testTilesWorkerHook = nil }()

		tl := NewTiles(s, r)
		var seen []int
		gotPanic := fn(tl, &seen)
		if gotPanic == nil {
			t.Fatal("expected panic, got nil")
		}
		// Ensure no worker leaked and pool remains healthy.
		tl.Discard()
		testTilesWorkerHook = nil
		checkTl := NewTiles(s, r)
		n := checkTl.Draw(r, func(int, image.Point, *image.Alpha) {})
		if n != checkTl.Touched() {
			t.Fatalf("post-panic recovery draw mismatch: %d vs %d", n, checkTl.Touched())
		}
		checkTl.Discard()
	}

	t.Run("subworker_panic_prefix", func(t *testing.T) {
		runPanicCase(t, 2, func(tl *Tiles, seen *[]int) (caught any) {
			if runtime.GOOS == "js" || runtime.GOMAXPROCS(0) < 2 {
				t.Skip("requires >= 2 concurrent workers")
			}
			var callerOnce, subOnce sync.Once
			callerPicked := make(chan struct{})
			subDone := make(chan struct{})
			callerTile := int32(-1)
			chosenFail := int32(-1)
			testTilesWorkerHook = func(tileIdx int32) {
				if isCallerWorkerFrame() {
					callerOnce.Do(func() {
						callerTile = tileIdx
						close(callerPicked)
						<-subDone
					})
					return
				}
				<-callerPicked
				if tileIdx > callerTile {
					subOnce.Do(func() {
						chosenFail = tileIdx
						close(subDone)
						panic("subworker-boom")
					})
				}
			}
			defer func() {
				caught = recover()
				if caught != "subworker-boom" {
					t.Errorf("expected subworker-boom, got %v", caught)
				}
				if chosenFail <= 0 {
					t.Errorf("subworker did not panic on a later tile: chosenFail=%d", chosenFail)
				}
				if len(*seen) != int(chosenFail) {
					t.Errorf("published len=%d want %d (seen=%v)", len(*seen), chosenFail, *seen)
				}
				for idx, i := range *seen {
					if i != idx || int32(i) >= chosenFail {
						t.Errorf("unexpected published tile %d at %d (fail=%d)", i, idx, chosenFail)
					}
				}
				for i := int32(0); i < chosenFail; i++ {
					if !tl.tiles[i].done {
						t.Errorf("prefix tile %d < %d not committed", i, chosenFail)
					}
				}
				for i := chosenFail; i < int32(tl.Touched()); i++ {
					if tl.tiles[i].done {
						t.Errorf("tile %d >= %d committed prematurely", i, chosenFail)
					}
				}
			}()
			tl.Draw(r, func(i int, _ image.Point, _ *image.Alpha) {
				*seen = append(*seen, i)
			})
			return nil
		})
	})

	t.Run("caller_worker_panic_prefix", func(t *testing.T) {
		prev := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prev)
		defer func() { testTilesWorkerHook = nil }()
		if runtime.GOOS == "js" || runtime.GOMAXPROCS(0) < 2 {
			t.Skip("requires >= 2 concurrent workers")
		}

		tl := NewTiles(s, r)
		var mu sync.Mutex
		callerFailTile := int32(-1)
		subArrived := make(chan struct{})
		releaseSub := make(chan struct{})
		var subOnce, callerOnce sync.Once
		testTilesWorkerHook = func(tileIdx int32) {
			if isCallerWorkerFrame() {
				<-subArrived
				callerOnce.Do(func() {
					mu.Lock()
					callerFailTile = tileIdx
					mu.Unlock()
					close(releaseSub)
					panic("caller-boom")
				})
				return
			}
			subOnce.Do(func() {
				close(subArrived)
				<-releaseSub
			})
		}
		var seen []int
		var caught any
		func() {
			defer func() { caught = recover() }()
			tl.Draw(r, func(i int, _ image.Point, _ *image.Alpha) {
				seen = append(seen, i)
			})
		}()
		if caught != "caller-boom" {
			t.Fatalf("expected caller-boom, got %v", caught)
		}
		if callerFailTile < 0 {
			t.Fatal("caller did not hit hook")
		}
		for _, i := range seen {
			if int32(i) >= callerFailTile {
				t.Fatalf("published tile %d >= failed tile %d", i, callerFailTile)
			}
		}
		for i := int32(0); i < callerFailTile; i++ {
			if !tl.tiles[i].done {
				t.Fatalf("tile %d before failure not committed", i)
			}
		}
		for i := callerFailTile; i < int32(tl.Touched()); i++ {
			if tl.tiles[i].done {
				t.Fatalf("tile %d at/after failure committed prematurely", i)
			}
		}
		if tl.grid == nil {
			t.Fatal("grid released prematurely on panic")
		}
		tl.Discard()
	})

	t.Run("dual_panic_preserves_earliest", func(t *testing.T) {
		prev := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(prev)
		defer func() { testTilesWorkerHook = nil }()
		if runtime.GOOS == "js" || runtime.GOMAXPROCS(0) < 2 {
			t.Skip("requires >= 2 concurrent workers")
		}

		tl := NewTiles(s, r)
		// Synchronize so the later tile (idx >= 1) panics BEFORE the earlier tile (idx == 0).
		laterPanicked := make(chan struct{})
		var mu sync.Mutex
		var earlierTile int32 = -1
		var laterTile int32 = -1
		var saw [2]int32
		var count int
		bothIn := make(chan struct{})
		testTilesWorkerHook = func(tileIdx int32) {
			mu.Lock()
			if count < 2 {
				saw[count] = tileIdx
				count++
				if count == 2 {
					if saw[0] < saw[1] {
						earlierTile, laterTile = saw[0], saw[1]
					} else {
						earlierTile, laterTile = saw[1], saw[0]
					}
					close(bothIn)
				}
			}
			mu.Unlock()
			<-bothIn
			if tileIdx == laterTile {
				close(laterPanicked)
				panic("later-boom")
			}
			if tileIdx == earlierTile {
				<-laterPanicked
				panic("earlier-boom")
			}
		}
		var seen []int
		var caught any
		func() {
			defer func() { caught = recover() }()
			tl.Draw(r, func(i int, _ image.Point, _ *image.Alpha) {
				seen = append(seen, i)
			})
		}()
		if caught != "earlier-boom" {
			t.Fatalf("expected earliest slot panic (earlier-boom), got %v", caught)
		}
		if len(seen) != int(earlierTile) {
			t.Fatalf("expected %d callbacks before earliest fail (%d), got %v", earlierTile, earlierTile, seen)
		}
		for i := int(earlierTile); i < tl.Touched(); i++ {
			if tl.tiles[i].done {
				t.Fatalf("tile %d >= earlierTile %d committed", i, earlierTile)
			}
		}
		tl.Discard()
	})

	t.Run("second_batch_panic", func(t *testing.T) {
		prev := runtime.GOMAXPROCS(4)
		defer runtime.GOMAXPROCS(prev)
		defer func() { testTilesWorkerHook = nil }()

		// 16 x 5 = 80 tiles -> batch 1 has 64 tiles (0..63), batch 2 has 16 tiles (64..79).
		p := new(Path)
		for row := range 5 {
			for col := range 16 {
				x0 := float64(col*TileSize + 8)
				y0 := float64(row*TileSize + 32)
				for seg := range 6 {
					x := float32(x0 + float64(seg)*8)
					y := float32(y0 + 16*math.Sin(float64(seg)))
					if row == 0 && col == 0 && seg == 0 {
						p.MoveTo(x, y)
					} else {
						p.LineTo(x, y)
					}
				}
			}
		}
		op := Operation{Path: p, Transform: Transform{Scale: 1}, Tolerance: 0.25, Stroke: &StrokeStyle{Width: 3, Join: JoinRound}}
		sh, _ := op.Shape()
		rect80 := image.Rect(0, 0, 16*TileSize, 5*TileSize)
		tl := NewTiles(sh, rect80)
		if tl.Touched() != 80 {
			t.Fatalf("expected 80 tiles, got %d", tl.Touched())
		}
		testTilesWorkerHook = func(tileIdx int32) {
			if tileIdx == 67 {
				panic("batch2-boom")
			}
		}
		var seen []int
		var caught any
		func() {
			defer func() { caught = recover() }()
			tl.Draw(rect80, func(i int, _ image.Point, _ *image.Alpha) {
				seen = append(seen, i)
			})
		}()
		if caught != "batch2-boom" {
			t.Fatalf("expected batch2-boom, got %v", caught)
		}
		if len(seen) != 67 {
			t.Fatalf("expected 67 published tiles (batch 1 + prefix of batch 2), got %d", len(seen))
		}
		for i := range 67 {
			if !tl.tiles[i].done {
				t.Fatalf("tile %d should be done", i)
			}
		}
		for i := 67; i < 80; i++ {
			if tl.tiles[i].done {
				t.Fatalf("tile %d should not be done", i)
			}
		}
		if tl.todo != 80-67 || tl.grid == nil {
			t.Fatalf("unexpected post-panic todo=%d grid=%v", tl.todo, tl.grid != nil)
		}
		tl.Discard()
	})

	t.Run("prior_fn_panic_beats_later_worker_panic", func(t *testing.T) {
		prev := runtime.GOMAXPROCS(4)
		defer runtime.GOMAXPROCS(prev)
		defer func() { testTilesWorkerHook = nil }()

		tl := NewTiles(s, r)
		testTilesWorkerHook = func(tileIdx int32) {
			if tileIdx == 6 {
				panic("later-worker-boom")
			}
		}
		var seen []int
		var caught any
		func() {
			defer func() { caught = recover() }()
			tl.Draw(r, func(i int, _ image.Point, _ *image.Alpha) {
				seen = append(seen, i)
				if i == 1 {
					panic("fn-tile1-boom")
				}
			})
		}()
		if caught != "fn-tile1-boom" {
			t.Fatalf("expected prior fn panic fn-tile1-boom, got %v", caught)
		}
		if !slices.Equal(seen, []int{0, 1}) {
			t.Fatalf("expected callbacks [0, 1], got %v", seen)
		}
		if !tl.tiles[0].done || !tl.tiles[1].done || tl.tiles[2].done {
			t.Fatalf("unexpected committed flags around fn panic: 0=%v 1=%v 2=%v",
				tl.tiles[0].done, tl.tiles[1].done, tl.tiles[2].done)
		}
		if tl.grid == nil {
			t.Fatal("grid prematurely released")
		}
		tl.Discard()
	})
}

func TestTilesParallelClipped(t *testing.T) {
	s := makeDenseGridTestShape(360, 0, 0, 256, 192)
	r := image.Rect(0, 0, 256, 192)
	clips := [][]Pt{
		{{10, 10}, {240, 20}, {230, 180}, {20, 170}},
		{{50, 0}, {210, 0}, {210, 192}, {50, 192}},
	}

	prev := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(prev)

	sn, st, sb, sf := recordTilesTrace(t, s, r, r, clips)
	if sn < 6 {
		t.Fatalf("expected multiple clipped tiles, got %d", sn)
	}
	for _, procs := range []int{2, 8} {
		runtime.GOMAXPROCS(procs)
		pn, pt, pb, pf := recordTilesTrace(t, s, r, r, clips)
		if pn != sn || pb != sb || pf != sf || len(pt) != len(st) {
			t.Fatalf("clipped procs=%d mismatch: n=%d/%d bytes=%d/%d len=%d/%d",
				procs, pn, sn, pb, sb, len(pt), len(st))
		}
		for k := range st {
			if st[k].i != pt[k].i || st[k].at != pt[k].at || st[k].todo != pt[k].todo ||
				st[k].bytes != pt[k].bytes || !bytes.Equal(st[k].pix, pt[k].pix) {
				t.Fatalf("clipped procs=%d cb %d mismatch", procs, k)
			}
		}
	}
}

func makeEllipseShape129() (*Shape, image.Rectangle) {
	// 129-point closed ellipse spanning 11 tiles in a 4x4 grid.
	pts := make([]Pt, 129)
	cx, cy, rx, ry := 128.0, 128.0, 108.0, 86.0
	for i := range pts {
		ang := 2 * math.Pi * float64(i) / 129.0
		pts[i] = Pt{cx + rx*math.Cos(ang), cy + ry*math.Sin(ang)}
	}
	s := &Shape{}
	s.add(pts...)
	lo, hi, _ := s.Bounds()
	r, _ := TileRegion(lo, hi)
	return s, r
}

func warmPoolsAcrossProcs(procs int, sample *Shape, sampleRect image.Rectangle) {
	var wg sync.WaitGroup
	gate := make(chan struct{})
	wg.Add(procs)
	for range procs {
		go func() {
			defer wg.Done()
			<-gate
			tl := NewTiles(sample, sampleRect)
			tl.Draw(sampleRect, func(int, image.Point, *image.Alpha) {})
			tl.Discard()
		}()
	}
	close(gate)
	wg.Wait()
}

func measureStableMallocs(procs, runs int, sample *Shape, sampleRect image.Rectangle, fn func()) (float64, float64) {
	runtime.GOMAXPROCS(procs)
	oldGC := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(oldGC)
	if sample != nil {
		warmPoolsAcrossProcs(procs, sample, sampleRect)
	}
	for range 4 {
		fn()
	}
	bestM, bestB := math.MaxFloat64, math.MaxFloat64
	for attempt := 0; attempt < 5; attempt++ {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range runs {
			fn()
		}
		runtime.ReadMemStats(&after)
		avgM := float64(after.Mallocs-before.Mallocs) / float64(runs)
		avgB := float64(after.TotalAlloc-before.TotalAlloc) / float64(runs)
		if after.NumGC == before.NumGC && (avgM < bestM || (avgM == bestM && avgB < bestB)) {
			bestM, bestB = avgM, avgB
		}
	}
	return bestM, bestB
}

func TestTilesParallelAdmission(t *testing.T) {
	prev := runtime.GOMAXPROCS(8)
	defer runtime.GOMAXPROCS(prev)
	noop := func(int, image.Point, *image.Alpha) {}
	skipAllocs := paintRaceDetector() || runtime.GOOS == "js"

	// 1. Edge threshold boundaries: 511, 512, 513, 1023, 1024, 1025.
	for _, targetEdges := range []int{511, 512, 513, 1023, 1024, 1025} {
		s, r := makeExactEdgeGridShape(targetEdges)
		probe := NewTiles(s, r)
		if probe.grid == nil || len(probe.grid.edges) != targetEdges {
			t.Fatalf("targetEdges=%d: got grid=%v edges=%d", targetEdges, probe.grid != nil, len(probe.grid.edges))
		}
		c0, c1 := int32(0), int32((r.Dx()-1)/TileSize)
		k0, k1 := 0, (r.Dy()-1)/TileSize
		runtime.GOMAXPROCS(1)
		if probe.shouldParallelDraw(k0, k1, c0, c1) {
			t.Fatalf("targetEdges=%d: shouldParallelDraw true at GOMAXPROCS=1", targetEdges)
		}
		runtime.GOMAXPROCS(8)
		wantPar := targetEdges >= minParallelEdges && runtime.GOOS != "js" && runtime.GOMAXPROCS(0) > 1
		if gotPar := probe.shouldParallelDraw(k0, k1, c0, c1); gotPar != wantPar {
			t.Fatalf("targetEdges=%d: shouldParallelDraw=%v want %v", targetEdges, gotPar, wantPar)
		}
		probe.Discard()

		if !skipAllocs {
			serialAllocs, serialBytes := measureStableMallocs(1, 20, s, r, func() {
				tl := NewTiles(s, r)
				tl.Draw(r, noop)
				tl.Discard()
			})
			parAllocs, parBytes := measureStableMallocs(8, 20, s, r, func() {
				tl := NewTiles(s, r)
				tl.Draw(r, noop)
				tl.Discard()
			})
			t.Logf("edges=%d serial=(%.2f allocs, %.0f B) par=(%.2f allocs, %.0f B)",
				targetEdges, serialAllocs, serialBytes, parAllocs, parBytes)
			if targetEdges < minParallelEdges && (parAllocs > serialAllocs || parBytes > serialBytes) {
				t.Fatalf("edges=%d (< %d) added allocations: par=(%.2f, %.0f) vs serial=(%.2f, %.0f)",
					targetEdges, minParallelEdges, parAllocs, parBytes, serialAllocs, serialBytes)
			}
		}

		// All-hot Draw must allocate 0 regardless of edge count.
		tlHot := NewTiles(s, r)
		tlHot.Draw(image.Rect(0, 0, TileSize, TileSize), noop) // 1 cold tile
		tlHot.Draw(r, noop)
		if !skipAllocs {
			if n, b := measureStableMallocs(8, 50, nil, image.Rectangle{}, func() { tlHot.Draw(r, noop) }); n != 0 || b != 0 {
				t.Fatalf("edges=%d all-hot Draw allocated (%.2f allocs, %.0f B)", targetEdges, n, b)
			}
		}
		tlHot.Discard()
	}

	// 2. 129-point ellipse (filled and stroked) must match v0.1.0-alpha.3 (1c15c5f) exact
	// allocations & bytes with 0 added allocations vs serial.
	// Note: elFill spans 12 touched tiles (31 allocs / 39,304 B on 1c15c5f), whereas
	// elStroke spans 10 touched tiles (27 allocs / 31,720 B on 1c15c5f; ADR §7.8's 28
	// refers to an 11-tile geometry, each extra non-empty tile adds 2 allocs: Alpha + Pix).
	// Deferring putScratch(sc) directly avoids the 16 B method-value closure of scratches.Put.
	elFill, elRect := makeEllipseShape129()
	tlEl := NewTiles(elFill, elRect)
	elTouched := tlEl.Touched()
	tlEl.Draw(elRect, noop)
	tlEl.Discard()
	if !skipAllocs {
		const (
			wantElFillAllocs = 31.0
			wantElFillBytes  = 39288.0
		)
		elSerial, elSerialB := measureStableMallocs(1, 30, elFill, elRect, func() {
			tl := NewTiles(elFill, elRect)
			tl.Draw(elRect, noop)
			tl.Discard()
		})
		elPar, elParB := measureStableMallocs(8, 30, elFill, elRect, func() {
			tl := NewTiles(elFill, elRect)
			tl.Draw(elRect, noop)
			tl.Discard()
		})
		t.Logf("129-pt filled ellipse (touched=%d): serial=(%.2f, %.0f B) par=(%.2f, %.0f B)",
			elTouched, elSerial, elSerialB, elPar, elParB)
		if elPar > elSerial || elParB > elSerialB || elPar > wantElFillAllocs || elParB > wantElFillBytes {
			t.Fatalf("129-pt filled ellipse exceeded 1c15c5f/serial budget: par=(%.2f, %.0f) serial=(%.2f, %.0f) want<=(%.0f, %.0f)",
				elPar, elParB, elSerial, elSerialB, wantElFillAllocs, wantElFillBytes)
		}
	}

	elStroke := Stroke([]Contour{{Pts: elFill.Polygon(0), Closed: true}}, StrokeStyle{Width: 3, Join: JoinRound}, 0.25)
	lo, hi, _ := elStroke.Bounds()
	elSRect, _ := TileRegion(lo, hi)
	tlS := NewTiles(elStroke, elSRect)
	elStrokeEdges := len(tlS.grid.edges)
	tlS.Draw(elSRect, noop)
	tlS.Discard()
	if !skipAllocs {
		const (
			wantElStrokeAllocs = 27.0
			wantElStrokeBytes  = 31704.0
		)
		elSSerial, elSSerialB := measureStableMallocs(1, 30, elStroke, elSRect, func() {
			tl := NewTiles(elStroke, elSRect)
			tl.Draw(elSRect, noop)
			tl.Discard()
		})
		elSPar, elSParB := measureStableMallocs(8, 30, elStroke, elSRect, func() {
			tl := NewTiles(elStroke, elSRect)
			tl.Draw(elSRect, noop)
			tl.Discard()
		})
		t.Logf("129-pt stroked ellipse (edges=%d): serial=(%.2f, %.0f B) par=(%.2f, %.0f B)",
			elStrokeEdges, elSSerial, elSSerialB, elSPar, elSParB)
		if elSPar > elSSerial || elSParB > elSSerialB || elSPar > wantElStrokeAllocs || elSParB > wantElStrokeBytes {
			t.Fatalf("129-pt stroked ellipse exceeded 1c15c5f/serial budget: par=(%.2f, %.0f) serial=(%.2f, %.0f) want<=(%.0f, %.0f)",
				elSPar, elSParB, elSSerial, elSSerialB, wantElStrokeAllocs, wantElStrokeBytes)
		}
	}

	// 3. Single cold tile and nil-grid / todo < 2 guards must stay serial with 0 extra allocs.
	bigS, bigR := makeExactEdgeGridShape(1400)
	singleRect := image.Rect(0, 0, TileSize, TileSize)
	probeBig := NewTiles(bigS, bigR)
	if probeBig.shouldParallelDraw(0, 0, 0, 0) {
		t.Fatal("single cold tile must not enter parallel draw")
	}
	probeBig.Discard()

	eoShape := &Shape{FillRule: FillEvenOdd}
	eoShape.add(elFill.Polygon(0)...)
	probeEO := NewTiles(eoShape, elRect)
	if probeEO.grid != nil || probeEO.shouldParallelDraw(0, 1, 0, 1) {
		t.Fatal("nil grid (EvenOdd) must not enter parallel draw")
	}
	probeEO.Draw(elRect, noop)
	probeEO.Discard()

	if !skipAllocs {
		s1, b1 := measureStableMallocs(1, 20, bigS, bigR, func() {
			tl := NewTiles(bigS, bigR)
			tl.Draw(singleRect, noop)
			tl.Discard()
		})
		p1, pb1 := measureStableMallocs(8, 20, bigS, bigR, func() {
			tl := NewTiles(bigS, bigR)
			tl.Draw(singleRect, noop)
			tl.Discard()
		})
		if p1 > s1 || pb1 > b1 {
			t.Fatalf("single-cold-tile Draw added allocs: par=(%.2f, %.0f B) vs serial=(%.2f, %.0f B)", p1, pb1, s1, b1)
		}
	}

	// 4. t.todo < 2 and duplicate commit protection.
	tlTodo1 := NewTiles(bigS, bigR)
	for idx := 1; idx < tlTodo1.Touched(); idx++ {
		k, c := idx/4, idx%4
		tlTodo1.Draw(image.Rect(c*TileSize, k*TileSize, (c+1)*TileSize, (k+1)*TileSize), noop)
	}
	if tlTodo1.todo != 1 || tlTodo1.shouldParallelDraw(0, 3, 0, 3) {
		t.Fatalf("expected todo=1 serial fallback, got todo=%d", tlTodo1.todo)
	}
	if tlTodo1.commitTileMask(1, &image.Alpha{Pix: []byte{1}}) {
		t.Fatal("commitTileMask must return false when tile is already done")
	}
	tlTodo1.Draw(bigR, noop)
	tlTodo1.Discard()

	// 5. Active workspace budget: 100k repeated rectangles across 8 tiles (200k edges/tile),
	// mid-density throttling, huge clipPolys, and 9-chart-scale distributed density.
	runtime.GOMAXPROCS(8)
	// 5a. 100k repeated rects spanning 8 tiles vertically (64x512, x in [8,56], y in [8.2, 504.2]).
	rect100k := &Shape{}
	for range 100_000 {
		rect100k.add(Pt{8.2, 8.2}, Pt{56.2, 8.2}, Pt{56.2, 504.2}, Pt{8.2, 504.2})
	}
	rect8Tiles := image.Rect(0, 0, TileSize, 8*TileSize)
	tl100k := NewTiles(rect100k, rect8Tiles)
	if tl100k.grid == nil || len(tl100k.grid.edges) != 200_000 {
		t.Fatalf("expected 200k edges in 8-tile grid, got grid=%v edges=%d", tl100k.grid != nil, len(tl100k.grid.edges))
	}
	if tl100k.shouldParallelDraw(0, 7, 0, 0) {
		t.Fatal("200k-edge/tile workspace exceeds 32 MiB budget and must fall back to serial")
	}
	// Draw a narrow horizontal band across two tiles and compare byte-for-byte against Coverage.
	bandRect := image.Rect(0, 63, TileSize, 65)
	gotBand := make([]byte, 2*TileSize*TileSize)
	nBand := tl100k.Draw(bandRect, func(_ int, at image.Point, m *image.Alpha) {
		copy(gotBand[at.Y*TileSize:], m.Pix)
	})
	if nBand != 2 {
		t.Fatalf("100k repeated rects band expected 2 settled tiles, got %d", nBand)
	}
	tl100k.Discard()
	covCheck := Coverage(rect100k, bandRect)
	if covCheck == nil || covCheck.AlphaAt(20, 0).A != 255 || covCheck.AlphaAt(2, 0).A != 0 {
		t.Fatal("100k repeated rects reference coverage mismatch")
	}
	if !bytes.Equal(gotBand[63*TileSize:65*TileSize], covCheck.Pix) {
		t.Fatal("100k repeated rects serial fallback band output differs from Coverage")
	}

	// 5b. Overlapping 10,691 non-coincident rects + outer rect + 16 complex-row edges inside
	// y=[256, 257) (total 21,400 edges): spans 4 drawn cold tiles, throttles to 4 workers,
	// triggers winBand admission (>= 32 edges, >= 8 slabs) + real uCrossings self-intersection
	// + zero-winding coincident fallback, and matches Coverage byte-for-byte.
	if runtime.GOOS != "js" && runtime.GOMAXPROCS(0) > 1 {
		bowtieShape := &Shape{}
		// Outer enclosure pushes winding inside [8.2, 20.2] away from zero so the 10,691 nested
		// rects skip cleanly via Case A without prematurely triggering coincident rollback.
		bowtieShape.add(Pt{8.0, 8.0}, Pt{22.0, 8.0}, Pt{22.0, 504.4}, Pt{8.0, 504.4})
		for k := range 10_691 {
			xL := 8.2 + float64(k)*0.0005
			xR := 20.2 - float64(k)*0.0005
			bowtieShape.add(Pt{xL, 8.2}, Pt{xR, 8.2}, Pt{xR, 504.2}, Pt{xL, 504.2})
		}
		// 16 edges in complex pixel row y=[256, 257) (tile 4):
		// - 2 edges: thin top-subslab bridge [7.8, 56.4] x [256.0, 256.04] uniting all 21,400 edges into 1 band
		bowtieShape.add(Pt{7.8, 256.0}, Pt{56.4, 256.04}, Pt{7.8, 256.04})
		// - 4 edges: self-intersecting bowtie inside window 0 ([256.1, 256.3], crossing at y=256.2)
		bowtieShape.add(Pt{24.0, 256.1}, Pt{28.0, 256.3}, Pt{28.0, 256.1}, Pt{24.0, 256.3})
		// - 6 edges: 3 staggered triangles yielding 6 distinct breakpoints in [256.15, 256.65]
		for k := range 3 {
			y0 := 256.15 + float64(k)*0.2
			y1 := y0 + 0.1
			x := 30.0 + float64(k)*1.5
			bowtieShape.add(Pt{x, y0}, Pt{x + 1.0, y0}, Pt{x + 0.5, y1})
		}
		// - 4 edges: zero-winding coincident triangle pair in window 1 ([256.75, 256.95]) triggering rollback
		bowtieShape.add(Pt{40.0, 256.75}, Pt{44.0, 256.75}, Pt{42.0, 256.95})
		bowtieShape.add(Pt{40.0, 256.75}, Pt{42.0, 256.95}, Pt{44.0, 256.75})

		tlBowtie := NewTiles(bowtieShape, rect8Tiles)
		if tlBowtie.grid == nil || len(tlBowtie.grid.edges) != 21_400 {
			t.Fatalf("expected 21,400 edges in bowtie grid, got %d", len(tlBowtie.grid.edges))
		}
		if ce4, _ := countGridCellWorkspace(tlBowtie.grid, 0, 4, 30_000, 100); ce4 != 21_400 {
			t.Fatalf("expected tile 4 cell to hold all 21,400 edges, got %d", ce4)
		}
		if !tlBowtie.shouldParallelDraw(1, 4, 0, 0) {
			t.Fatal("21,400-edge/tile grid should stay parallel with throttled worker budget")
		}
		jobs4 := []tileJob{
			{i: 1, k: 1, c: 0}, {i: 2, k: 2, c: 0}, {i: 3, k: 3, c: 0}, {i: 4, k: 4, c: 0},
		}
		jobs8 := make([]tileJob, 8)
		for k := range 8 {
			jobs8[k] = tileJob{i: int32(k), k: k, c: 0}
		}
		limitBowtie4, planBowtie4 := tlBowtie.batchWorkerLimit(jobs4)
		if limitBowtie4 != 4 || limitBowtie4*planBowtie4.totalBytes() > maxParWorkspaceBytes {
			t.Fatalf("21,400-edge/tile (4 jobs) expected worker limit 4 within 32 MiB (%d * %d), got %d",
				limitBowtie4, planBowtie4.totalBytes(), limitBowtie4)
		}
		limitBowtie8, planBowtie8 := tlBowtie.batchWorkerLimit(jobs8)
		if limitBowtie8 >= 8 || limitBowtie8 < 2 || limitBowtie8*planBowtie8.totalBytes() > maxParWorkspaceBytes {
			t.Fatalf("21,400-edge/tile (8 jobs) expected throttled worker limit in [2,7] within 32 MiB (%d * %d), got %d",
				limitBowtie8, planBowtie8.totalBytes(), limitBowtie8)
		}

		// White-box observe tile 4's scratch during parallel Draw to prove winBand buffers
		// and uCrossings were genuinely exercised in-flight.
		var hookMu sync.Mutex
		var tile4WinSlabs, tile4WinEdgeK0, tile4WinSnap, tile4Crossings int
		defer func() { testTilesScratchHook = nil }()
		testTilesScratchHook = func(tileIdx int32, sc *scratch, isClip bool) {
			if isClip || tileIdx != 4 {
				return
			}
			hookMu.Lock()
			tile4WinSlabs = max(tile4WinSlabs, cap(sc.wSlabIn))
			tile4WinEdgeK0 = max(tile4WinEdgeK0, cap(sc.wEdgeK0))
			tile4WinSnap = max(tile4WinSnap, cap(sc.wSnapDiff))
			tile4Crossings = max(tile4Crossings, cap(sc.uCrossings))
			hookMu.Unlock()
		}

		// Draw 4 cold tiles [64, 320) covering tiles 1, 2, 3, 4 (including complex row y=256).
		bandBowtie := image.Rect(0, 64, TileSize, 320)
		gotBowtie := make([]byte, bandBowtie.Dx()*bandBowtie.Dy())
		if n := tlBowtie.Draw(bandBowtie, func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				dstOff := (at.Y - bandBowtie.Min.Y + y) * TileSize
				copy(gotBowtie[dstOff:dstOff+TileSize], m.Pix[y*m.Stride:y*m.Stride+TileSize])
			}
		}); n != 4 {
			t.Fatalf("21,400-edge bowtie band expected 4 cold tiles, got %d", n)
		}
		testTilesScratchHook = nil
		tlBowtie.Discard()

		if tile4WinSlabs < minWinSlabs || tile4WinEdgeK0 < 21_400 || tile4WinSnap == 0 || tile4Crossings == 0 {
			t.Fatalf("tile 4 failed to exercise winBand + uCrossings: wSlabIn=%d wEdgeK0=%d wSnapDiff=%d uCrossings=%d",
				tile4WinSlabs, tile4WinEdgeK0, tile4WinSnap, tile4Crossings)
		}

		// Also verify directly on row y=[256, 257) that winBand enters, populates uCrossings,
		// and rolls back to exact on the zero-winding coincident triangles.
		var probeEdges []unionHybridEdge
		var probeBand []unionActive
		for pi := range bowtieShape.Polygons() {
			poly := bowtieShape.Polygon(pi)
			prev := poly[len(poly)-1]
			for _, cur := range poly {
				a, b, dir := prev, cur, int8(1)
				prev = cur
				if a.Y == b.Y {
					continue
				}
				if a.Y > b.Y {
					a, b, dir = b, a, -1
				}
				if b.Y <= 256.0 || a.Y >= 257.0 {
					continue
				}
				e := unionHybridEdge{x0: a.X, y0: a.Y, x1: b.X, y1: b.Y, dxdy: (b.X - a.X) / (b.Y - a.Y), dir: dir}
				idx := int32(len(probeEdges))
				probeEdges = append(probeEdges, e)
				xt, xb := e.xAt(max(256.0, e.y0)), e.xAt(min(257.0, e.y1))
				probeBand = append(probeBand, unionActive{
					idx: idx, hasInterior: e.y0 > 256.0 || e.y1 < 257.0, dir: dir,
					xMin: min(xt, xb), xMax: max(xt, xb), xTop: xt, xBot: xb,
				})
			}
		}
		probeYs := collectBandTestYs(probeBand, probeEdges, nil, false, 256.0, 257.0)
		if len(probeBand) != 21_400 || len(probeYs)-1 < minWinSlabs {
			t.Fatalf("row 256 expected 21,400 band edges and >= %d slabs, got %d edges, %d slabs",
				minWinSlabs, len(probeBand), len(probeYs)-1)
		}
		var probeSC scratch
		probeDiff := make([]int64, TileSize+2)
		if _, _, _, _, okProbe := probeSC.rasterUnionBandWindowed(
			probeBand, probeEdges, nil, probeYs, false, false, probeDiff, 0, float64(TileSize), TileSize, 256.0, 257.0, 0, TileSize+1, -1,
		); okProbe || cap(probeSC.uCrossings) == 0 || len(probeSC.wSlabIn) < minWinSlabs {
			t.Fatalf("row 256 expected winBand rollback after hitting uCrossings: ok=%v uCrossingsCap=%d wSlabIn=%d",
				okProbe, cap(probeSC.uCrossings), len(probeSC.wSlabIn))
		}

		if wantBowtie := Coverage(bowtieShape, bandBowtie); wantBowtie == nil || !bytes.Equal(gotBowtie, wantBowtie.Pix) {
			t.Fatal("21,400-edge bowtie Draw output mismatch vs Coverage")
		}

		// 5b-2. Exact 8-way (14258/14259/14260) and 2-way (70299/70300) cell edge boundaries
		// derived directly from planParallelWorkspace confirming worker transitions (8->8->7 and 2->1 serial fallback).
		makeCellEdgeStack := func(n int) *Tiles {
			sh := &Shape{}
			pairs := n / 2
			if n%2 == 1 {
				pairs = (n - 3) / 2
			}
			for range pairs {
				sh.add(Pt{8.2, 8.2}, Pt{56.2, 8.2}, Pt{56.2, 504.2}, Pt{8.2, 504.2})
			}
			if n%2 == 1 {
				// Horizontal top edge ignored; remaining 3 non-horizontal edges all enter tile 0 ([0,64)).
				sh.add(Pt{8.2, 8.2}, Pt{48.2, 8.2}, Pt{38.2, 504.2}, Pt{18.2, 32.0})
			}
			return NewTiles(sh, rect8Tiles)
		}
		for _, tc := range []struct {
			edges     int
			wantPar   bool
			wantLimit int
		}{
			{14258, true, 8},
			{14259, true, 8},
			{14260, true, 7},
			{70299, true, 2},
			{70300, false, 1},
		} {
			tlB := makeCellEdgeStack(tc.edges)
			if len(tlB.grid.edges) != tc.edges {
				t.Fatalf("cell edge stack %d built %d edges", tc.edges, len(tlB.grid.edges))
			}
			if gotPar := tlB.shouldParallelDraw(0, 7, 0, 0); gotPar != tc.wantPar {
				t.Fatalf("edges=%d shouldParallelDraw=%v, want %v", tc.edges, gotPar, tc.wantPar)
			}
			if gotLim, _ := tlB.batchWorkerLimit(jobs8); gotLim != tc.wantLimit {
				t.Fatalf("edges=%d batchWorkerLimit=%d, want %d", tc.edges, gotLim, tc.wantLimit)
			}
			tlB.Discard()
		}
	}

	// 5c. Huge clipPolys exceeding per-worker / 2-worker budget throttles or falls back to serial.
	hugeClip := make([][]Pt, 1)
	hugeClip[0] = make([]Pt, 210_000)
	for i := range hugeClip[0] {
		ang := 2 * math.Pi * float64(i) / float64(len(hugeClip[0]))
		hugeClip[0][i] = Pt{128 + 110*math.Cos(ang), 128 + 110*math.Sin(ang)}
	}
	tlHugeClip := NewTilesClipped(bigS, bigR, hugeClip)
	if tlHugeClip.shouldParallelDraw(0, 3, 0, 3) {
		t.Fatal("210k-vertex clipPolys must exceed 32 MiB parallel budget and fall back to serial")
	}
	tlHugeClip.Discard()

	if runtime.GOOS != "js" && runtime.GOMAXPROCS(0) > 1 {
		midClip := [][]Pt{hugeClip[0][:28_000]}
		tlMidClip := NewTilesClipped(bigS, bigR, midClip)
		if !tlMidClip.shouldParallelDraw(0, 3, 0, 3) {
			t.Fatal("28k-vertex clipPolys should remain parallel with throttled workers")
		}
		jobs4 := []tileJob{{k: 0, c: 0}, {k: 0, c: 1}, {k: 1, c: 0}, {k: 1, c: 1}}
		if limit, _ := tlMidClip.batchWorkerLimit(jobs4); limit <= 1 || limit > 3 {
			t.Fatalf("expected 28k-vertex clipPolys worker limit in [2,3], got %d", limit)
		}
		tlMidClip.Discard()

		// 5d. Representative 9-chart-scale distributed shape (~120k total edges across 64 tiles,
		// <= 2k edges/tile) and 2,016-pt chart-scale cubic waveform: iterate ALL actual batches
		// (not just the first 16 tiles) to verify zero batch throttling regressions.
		chartScale := makeDenseGridTestShape(20_000, 8, 8, 1000, 240)
		chartRect := image.Rect(0, 0, 1024, 256)
		tlChart := NewTiles(chartScale, chartRect)
		if tlChart.grid == nil || len(tlChart.grid.edges) < 53_000 {
			t.Fatalf("expected >= 53k chart-scale edges, got %d", len(tlChart.grid.edges))
		}
		if !tlChart.shouldParallelDraw(0, 3, 0, 15) {
			t.Fatal("distributed chart-scale shape must stay parallel")
		}
		var chartJobs []tileJob
		for k := range 4 {
			for _, sp := range tlChart.spans[tlChart.rows[k]:tlChart.rows[k+1]] {
				for c := sp.c0; c <= sp.c1; c++ {
					chartJobs = append(chartJobs, tileJob{i: sp.first + c - sp.c0, k: k, c: c})
				}
			}
		}
		if len(chartJobs) < 64 {
			t.Fatalf("expected >= 64 distributed chart jobs across multiple batches, got %d", len(chartJobs))
		}
		for off := 0; off < len(chartJobs); off += maxParTileBatch {
			batch := chartJobs[off:min(len(chartJobs), off+maxParTileBatch)]
			if limit, _ := tlChart.batchWorkerLimit(batch); limit != runtime.GOMAXPROCS(0) {
				t.Fatalf("distributed batch [%d:%d] expected full worker limit %d, got %d",
					off, off+len(batch), runtime.GOMAXPROCS(0), limit)
			}
		}
		tlChart.Discard()

		// Also verify all actual batches on a 2,016-point 2x panel-scale (752x416) Monotone-like
		// stroked cubic waveform matching the chart dashboard's 5-step jitter + 173-step spikes.
		pPanel := new(Path)
		var uP, vP float32
		for i := range 2016 {
			x := float32(16 + 720*float64(i)/2015.0)
			y := float32(390.0)
			if i%173 == 0 {
				y = 390.0 - 2.0*float32(100+i%29)
			} else if i%5 == 0 {
				y -= float32((43*i+7*(i/11))%13) * 0.5
			}
			if i == 0 {
				pPanel.MoveTo(x, y)
			} else {
				d := (x - uP) / 3
				pPanel.CubicTo(uP+d, vP, x-d, y, x, y)
			}
			uP, vP = x, y
		}
		opPanel := Operation{
			Path:      pPanel,
			Transform: Transform{Scale: 1},
			Tolerance: 0.25,
			Stroke:    &StrokeStyle{Width: 4, Join: JoinRound, Cap: CapRound},
		}
		sPanel, okPanel := opPanel.Shape()
		if !okPanel {
			t.Fatal("panel-scale cubic shape failed")
		}
		panelRect := image.Rect(0, 0, 768, 448)
		tlPanel := NewTiles(sPanel, panelRect)
		var panelJobs []tileJob
		for k := range ceilDiv(panelRect.Dy()) {
			for _, sp := range tlPanel.spans[tlPanel.rows[k]:tlPanel.rows[k+1]] {
				for c := sp.c0; c <= sp.c1; c++ {
					panelJobs = append(panelJobs, tileJob{i: sp.first + c - sp.c0, k: k, c: c})
				}
			}
		}
		if len(panelJobs) == 0 {
			t.Fatal("expected non-empty panel-scale jobs")
		}
		for off := 0; off < len(panelJobs); off += maxParTileBatch {
			batch := panelJobs[off:min(len(panelJobs), off+maxParTileBatch)]
			if limit, _ := tlPanel.batchWorkerLimit(batch); limit != runtime.GOMAXPROCS(0) {
				t.Fatalf("panel batch [%d:%d] expected full worker limit %d, got %d",
					off, off+len(batch), runtime.GOMAXPROCS(0), limit)
			}
		}
		tlPanel.Discard()
	}
}

func checkSlicePlanBound[T any](t *testing.T, elemSize int, lengths []int) {
	t.Helper()
	for _, n := range lengths {
		mc, mb := planSliceBudget(n, elemSize, false)
		sMake := make([]T, n)
		if cap(sMake) > mc || cap(sMake)*elemSize > mb {
			t.Fatalf("make([]T(%dB), %d): cap=%d (%d B) exceeded plan (%d, %d B)",
				elemSize, n, cap(sMake), cap(sMake)*elemSize, mc, mb)
		}
		ac, ab := planSliceBudget(n, elemSize, true)
		var zero T
		for _, startCap := range []int{0, max(0, n/2), max(0, n-1)} {
			s := make([]T, 0, startCap)
			for range n {
				s = append(s, zero)
			}
			if cap(s) > ac || cap(s)*elemSize > ab {
				t.Fatalf("append([]T(%dB), start=%d, n=%d): cap=%d (%d B) exceeded plan (%d, %d B)",
					elemSize, startCap, n, cap(s), cap(s)*elemSize, ac, ab)
			}
		}
	}
}

func TestTilesParallelActiveWorkspaceBudget(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}

	// 1. Exhaustive runtime invariant check: Go make/append actual cap*sizeof never exceeds planSliceBudget.
	testLengths := []int{0, 1, 2, 3, 4, 8, 16, 32, 64, 66, 128, 255, 256, 257, 258, 512, 1194, 2390, 6656, 14259, 21400}
	checkSlicePlanBound[byte](t, 1, testLengths)
	checkSlicePlanBound[int32](t, 4, testLengths)
	checkSlicePlanBound[float64](t, 8, testLengths)
	checkSlicePlanBound[unionLeftEvent](t, int(unsafe.Sizeof(unionLeftEvent{})), testLengths)
	checkSlicePlanBound[unionSlabEdge](t, int(unsafe.Sizeof(unionSlabEdge{})), testLengths)
	checkSlicePlanBound[unionActive](t, int(unsafe.Sizeof(unionActive{})), testLengths)
	checkSlicePlanBound[unionHybridEdge](t, int(unsafe.Sizeof(unionHybridEdge{})), testLengths)
	checkSlicePlanBound[winComp](t, int(unsafe.Sizeof(winComp{})), []int{0, 1, 16, 64, 258})

	// Overflow / negative plan guards must saturate cleanly without wrapping.
	if pNeg := planRowsWorkspace(-1, 0, false); pNeg.bytes <= maxParWorkspaceBytes {
		t.Fatalf("negative maxEdges plan must saturate > 32 MiB, got %d", pNeg.bytes)
	}
	if pHuge := planRowsWorkspace(maxParWorkspaceBytes/8+1, 0, false); pHuge.bytes <= maxParWorkspaceBytes {
		t.Fatalf("oversized maxEdges plan must saturate > 32 MiB, got %d", pHuge.bytes)
	}
	if pClipOverflow := planParallelWorkspace(1400, 0, 210_000); pClipOverflow.totalBytes() <= maxParWorkspaceBytes {
		t.Fatalf("oversized clip plan must saturate > 32 MiB, got %d", pClipOverflow.totalBytes())
	}

	// 2. Deterministic pool-trimming & zero-stacking regression (64-way x 1,194 edges / 0 left events):
	// First build a dirty scratch containing BOTH 6,656 pooled left-event buffers (~241 KiB) AND
	// a 23k-rect Coverage uGrid (>= 7.36 MiB), then verify unified planning drops left-event slices
	// to 0 when maxCellEvs == 0 so subsequent rasterization stays strictly within 32 MiB / 64 (524,288 B).
	rEv := image.Rect(0, 0, 192, 128)
	evShape := &Shape{}
	for range 6_656 {
		evShape.add(Pt{8, 8}, Pt{184, 8}, Pt{184, 128}, Pt{8, 128})
	}
	tlEv := NewTiles(evShape, rEv)
	if tlEv.grid == nil || len(tlEv.grid.colEvs) < 6_656 {
		t.Fatalf("expected >= 6,656 colEvs in 192x128 grid, got %d", len(tlEv.grid.colEvs))
	}
	dirtySC := &scratch{}
	var evBuf [TileSize * TileSize]byte
	dirtySC.rasterUnionGridCell(tlEv.grid, 1, 0, TileSize, TileSize, evBuf[:], TileSize)
	tlEv.Discard()
	evRetainedBytes := sliceCapBytes(dirtySC.uLocalEvs) + sliceCapBytes(dirtySC.uRowEvents) + sliceCapBytes(dirtySC.uLocalEvNext)
	if evRetainedBytes < 240_000 {
		t.Fatalf("expected >= 240,000 B retained left-event buffers, got %d", evRetainedBytes)
	}
	r23k := image.Rect(0, 0, 320, 256)
	rect23k := &Shape{}
	for range 23_000 {
		rect23k.add(Pt{8, 8}, Pt{312, 8}, Pt{312, 248}, Pt{8, 248})
	}
	dirtySC.coverage(rect23k, nil, 0, 0, r23k.Dx(), r23k.Dy())
	trimScratchForPool(dirtySC)
	if preWarmBytes := scratchCapBytes(dirtySC); preWarmBytes < 7_360_000 {
		t.Fatalf("expected combined dirty scratch >= 7,360,000 B after pool trim, got %d", preWarmBytes)
	}

	sh64 := &Shape{}
	for i := range 596 {
		x0 := 24.1 + 0.15*float64(i)/596.0
		y0 := 0.01 + 0.01*float64(i)/596.0
		y1 := 0.97 + 0.01*float64(i)/596.0
		sh64.add(Pt{x0, y0}, Pt{x0 + 0.0001, y0}, Pt{x0 + 0.0001, y1}, Pt{x0, y1})
	}
	sh64.add(Pt{23, 0}, Pt{25, 1}, Pt{23, 1})
	tl64 := NewTiles(sh64, image.Rect(0, 0, 128, 64))
	if tl64.grid == nil || len(tl64.grid.edges) != 1194 || len(tl64.grid.colEvs) != 0 {
		t.Fatalf("expected 1194 edges and 0 colEvs, got edges=%d colEvs=%d", len(tl64.grid.edges), len(tl64.grid.colEvs))
	}
	plan64 := planParallelWorkspace(1194, 0, 0)
	if w64 := allowedParallelWorkers(64, plan64); w64 != 64 {
		t.Fatalf("expected 64-way admission for (1194, 0, 0), got %d (workerBytes=%d)", w64, plan64.totalBytes())
	}
	if 64*plan64.totalBytes() > maxParWorkspaceBytes {
		t.Fatalf("64-way plan exceeded 32 MiB: 64 * %d = %d > %d",
			plan64.totalBytes(), 64*plan64.totalBytes(), maxParWorkspaceBytes)
	}

	trimScratchForParallel(dirtySC, plan64.main, false)
	if dirtySC.uGrid.edges != nil || dirtySC.uLocalEvs != nil || dirtySC.uRowEvents != nil || dirtySC.uLocalEvNext != nil {
		t.Fatal("trimScratchForParallel failed to drop unused uGrid and zero-event buffers")
	}
	var out64 [TileSize * TileSize]byte
	dirtySC.rasterUnionGridCell(tl64.grid, 0, 0, TileSize, TileSize, out64[:], TileSize)
	if cap(dirtySC.wSlabIn) < minWinSlabs || cap(dirtySC.uCrossings) == 0 {
		t.Fatalf("expected 1,194-edge tile to exercise winBand + uCrossings, got wSlabIn=%d uCrossings=%d",
			cap(dirtySC.wSlabIn), cap(dirtySC.uCrossings))
	}
	if got64 := scratchCapBytes(dirtySC); got64 > plan64.main.bytes || 64*got64 > maxParWorkspaceBytes {
		t.Fatalf("64-way single scratch exceeded budget: got=%d, plan=%d, 64x=%d (> %d)",
			got64, plan64.main.bytes, 64*got64, maxParWorkspaceBytes)
	}

	// Verify zero orthogonal stacking even when every buffer allowed by plan64.main starts pre-filled at its exact maxCap.
	maxedSC := &scratch{
		mask:        image.Alpha{Pix: make([]byte, plan64.main.maskCap)},
		uRowDiff:    make([]int64, 0, plan64.main.rowDiffCap),
		uLocalEdges: make([]unionHybridEdge, 0, plan64.main.edgeAppCap),
		uLocalNext:  make([]int32, 0, plan64.main.edgeNextCap),
		uActive:     make([]unionActive, 0, plan64.main.activeCap),
		uSlab:       make([]unionSlabEdge, 0, plan64.main.slabCap),
		uCrossings:  make([]unionCrossing, 0, plan64.main.crossingCap),
		uMinBot:     make([]float64, 0, plan64.main.minBotCap),
		uYs:         make([]float64, 0, plan64.main.ysCap),
		wSlabIn:     make([]int, 0, plan64.main.winSlabsCap),
		wLeftDelta:  make([]int, 0, plan64.main.winDeltaCap),
		wEdgeDelta:  make([]int, 0, plan64.main.winDeltaCap),
		wWinHead:    make([]int32, 0, plan64.main.winHeadCap),
		wEdgeK0:     make([]int32, 0, plan64.main.winEdgeMakeCap),
		wEdgeK1:     make([]int32, 0, plan64.main.winEdgeMakeCap),
		wEdgeNext:   make([]int32, 0, plan64.main.winEdgeMakeCap),
		wEdgeB0:     make([]int32, 0, plan64.main.winEdgeMakeCap),
		wCompEdges:  make([]int32, 0, plan64.main.winEdgeMakeCap),
		wEdgeLo:     make([]float64, 0, plan64.main.winEdgeLoHiCap),
		wEdgeHi:     make([]float64, 0, plan64.main.winEdgeLoHiCap),
		wWinActive:  make([]int32, 0, plan64.main.winEdgeAppCap),
		wCandEdges:  make([]int32, 0, plan64.main.winEdgeAppCap),
		wSnapDiff:   make([]int64, 0, plan64.main.winSnapDiffCap),
		wMaxRight:   make([]int32, 0, plan64.main.winBucket4Cap),
		wBucketComp: make([]int32, 0, plan64.main.winBucket4Cap),
		wCompRemap:  make([]int32, 0, plan64.main.winBucket4Cap),
		wComps:      make([]winComp, 0, plan64.main.winCompsCap),
	}
	trimScratchForParallel(maxedSC, plan64.main, false)
	maxedSC.rasterUnionGridCell(tl64.grid, 0, 0, TileSize, TileSize, out64[:], TileSize)
	if gotMaxed := scratchCapBytes(maxedSC); gotMaxed > plan64.main.bytes || 64*gotMaxed > maxParWorkspaceBytes {
		t.Fatalf("pre-maxed scratch stacked beyond plan: got=%d, plan=%d, 64x=%d",
			gotMaxed, plan64.main.bytes, 64*gotMaxed)
	}
	tl64.Discard()

	// 3. Concurrent live-worker peak verification (4-way x 21,400 edges) with explicit hit assertions.
	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)

	rect8Tiles := image.Rect(0, 0, TileSize, 8*TileSize)
	parShape := &Shape{}
	for k := range 10_700 {
		xL := 8.2 + float64(k%64)*0.001
		xR := 56.2 - float64(k%64)*0.001
		parShape.add(Pt{xL, 8.2}, Pt{xR, 8.2}, Pt{xR, 504.2}, Pt{xL, 504.2})
	}
	tl := NewTiles(parShape, rect8Tiles)
	if tl.grid == nil || len(tl.grid.edges) != 21_400 {
		t.Fatalf("expected 21,400 edges, got %d", len(tl.grid.edges))
	}

	var claimCount atomic.Int32
	claimReady := make(chan struct{})
	var exitCount atomic.Int32
	exitReady := make(chan struct{})
	var mu sync.Mutex
	var maxObservedSingle int
	var liveTotal int
	var liveWorkers int
	var mainHits int

	defer func() {
		testTilesWorkerHook = nil
		testTilesScratchHook = nil
	}()
	testTilesWorkerHook = func(int32) {
		if n := claimCount.Add(1); n <= 4 {
			if n == 4 {
				close(claimReady)
			} else {
				<-claimReady
			}
		}
	}
	testTilesScratchHook = func(tileIdx int32, sc *scratch, isClip bool) {
		b := scratchCapBytes(sc)
		mu.Lock()
		if !isClip {
			mainHits++
			if b > maxObservedSingle {
				maxObservedSingle = b
			}
			if tileIdx == -2 {
				liveTotal += b
				liveWorkers++
			}
		}
		mu.Unlock()
		if !isClip && tileIdx == -2 {
			if n := exitCount.Add(1); n == 4 {
				close(exitReady)
			} else if n < 4 {
				<-exitReady
			}
		}
	}

	n := tl.Draw(rect8Tiles, func(int, image.Point, *image.Alpha) {})
	tl.Discard()
	testTilesWorkerHook = nil
	testTilesScratchHook = nil
	if n != 8 || mainHits == 0 || liveWorkers != 4 {
		t.Fatalf("unexpected concurrent execution state: n=%d mainHits=%d liveWorkers=%d", n, mainHits, liveWorkers)
	}
	if liveTotal > maxParWorkspaceBytes {
		t.Fatalf("4 active worker scratches exceeded 32 MiB budget: %d > %d", liveTotal, maxParWorkspaceBytes)
	}
	t.Logf("concurrent 4x21.4k: liveWorkers=%d, maxSingle=%d, liveTotal=%d (<= %d)",
		liveWorkers, maxObservedSingle, liveTotal, maxParWorkspaceBytes)

	// 4. Clipped parallel workspace verification: require both main and clip scratch hooks to fire (> 0).
	clipShape := makeDenseGridTestShape(1400, 10, 10, 236, 172)
	clipRect := image.Rect(0, 0, 256, 192)
	clips := [][]Pt{{{16, 16}, {240, 20}, {236, 176}, {20, 172}}}
	tlClip := NewTilesClipped(clipShape, clipRect, clips)
	var clipMu sync.Mutex
	var maxMainClip, maxAuxClip, clipMainHits, clipAuxHits int
	testTilesScratchHook = func(tileIdx int32, sc *scratch, isClip bool) {
		b := scratchCapBytes(sc)
		clipMu.Lock()
		if isClip {
			clipAuxHits++
			if b > maxAuxClip {
				maxAuxClip = b
			}
		} else {
			clipMainHits++
			if b > maxMainClip {
				maxMainClip = b
			}
		}
		clipMu.Unlock()
	}
	nClip := tlClip.Draw(clipRect, func(int, image.Point, *image.Alpha) {})
	tlClip.Discard()
	testTilesScratchHook = nil
	if nClip < 6 || clipMainHits == 0 || clipAuxHits == 0 {
		t.Fatalf("clipped parallel hooks did not fire as expected: n=%d mainHits=%d auxHits=%d",
			nClip, clipMainHits, clipAuxHits)
	}
	if worstClipTotal := 4 * (maxMainClip + maxAuxClip); worstClipTotal > maxParWorkspaceBytes {
		t.Fatalf("clipped parallel workspace exceeded 32 MiB worst-case bound: 4*(%d+%d)=%d > %d",
			maxMainClip, maxAuxClip, worstClipTotal, maxParWorkspaceBytes)
	}

	// Verify clip-mode trimScratchForParallel clears uGrid/uLocal* and bounds clip scratch directly.
	clipDirty := &scratch{
		uGrid:       unionGrid{edges: make([]unionHybridEdge, 0, 1024)},
		uLocalEdges: make([]unionHybridEdge, 0, 1024),
		uLocalEvs:   make([]unionLeftEvent, 0, 1024),
		uEdges:      make([]unionHybridEdge, 0, maxPooledScratchLarge),
		mask:        image.Alpha{Pix: make([]byte, maxPooledMaskPix)},
	}
	clipPlan := planRowsWorkspace(4, 4, true)
	trimScratchForParallel(clipDirty, clipPlan, true)
	if clipDirty.uGrid.edges != nil || clipDirty.uLocalEdges != nil || clipDirty.uLocalEvs != nil ||
		clipDirty.uEdges != nil || clipDirty.mask.Pix != nil || scratchCapBytes(clipDirty) > clipPlan.bytes {
		t.Fatalf("clip-mode trim failed: bytes=%d > plan=%d", scratchCapBytes(clipDirty), clipPlan.bytes)
	}
}

func TestPutScratchPoolCaps(t *testing.T) {
	putScratch(nil) // safe no-op
	trimScratchForParallel(nil, rowsWorkspacePlan{}, false)
	if scratchCapBytes(nil) != 0 {
		t.Fatal("nil scratchCapBytes != 0")
	}

	// 1. At exact cap: all slices must be retained after putScratch.
	atCap := &scratch{
		buf:          make([]Pt, 0, maxPooledScratchPts),
		tmp:          make([]Pt, 0, maxPooledScratchPts),
		mask:         image.Alpha{Pix: make([]byte, maxPooledMaskPix), Stride: 512, Rect: image.Rect(0, 0, 512, 512)},
		rowDiff:      make([]float64, 0, maxPooledScratchSmall),
		eoEdges:      make([]eoEdge, 0, maxPooledScratchLarge),
		eoBuckets:    make([]int, 0, maxPooledScratchSmall),
		eoNext:       make([]int, 0, maxPooledScratchLarge),
		eoActive:     make([]int, 0, maxPooledScratchLarge),
		eoYs:         make([]float64, 0, maxPooledScratchFloat),
		uBuckets:     make([]int32, 0, maxPooledScratchSmall),
		uLeftBuckets: make([]int32, 0, maxPooledScratchSmall),
		uEdges:       make([]unionHybridEdge, 0, maxPooledScratchLarge),
		uNext:        make([]int32, 0, maxPooledScratchLarge),
		uLeftEvents:  make([]unionLeftEvent, 0, maxPooledScratchMedium),
		uLeftNext:    make([]int32, 0, maxPooledScratchMedium),
		uActive:      make([]unionActive, 0, maxPooledScratchMedium),
		uRowEvents:   make([]unionLeftEvent, 0, maxPooledScratchMedium),
		uYs:          make([]float64, 0, maxPooledScratchFloat),
		uSlab:        make([]unionSlabEdge, 0, maxPooledScratchLarge),
		uMinBot:      make([]float64, 0, maxPooledScratchFloat),
		uCrossings:   make([]unionCrossing, 0, maxPooledScratchLarge),
		uRowDiff:     make([]int64, 0, maxPooledScratchSmall),
		uLocalEdges:  make([]unionHybridEdge, 0, maxPooledScratchLarge),
		uLocalNext:   make([]int32, 0, maxPooledScratchLarge),
		uLocalEvs:    make([]unionLeftEvent, 0, maxPooledScratchMedium),
		uLocalEvNext: make([]int32, 0, maxPooledScratchMedium),
		uGrid: unionGrid{
			edges:     make([]unionHybridEdge, 0, maxPooledGridEdges),
			gridHeads: make([]int32, 0, unionMaxGridTiles),
			colHeads:  make([]int32, 0, unionMaxGridTiles),
			tileBase:  make([]int32, 0, unionMaxGridTiles),
			gridNext:  make([]int32, 0, maxPooledGridLinks),
			gridEdge:  make([]int32, 0, maxPooledGridLinks),
			colEvs:    make([]unionLeftEvent, 0, maxPooledGridLinks),
			colNext:   make([]int32, 0, maxPooledGridLinks),
		},
	}
	trimScratchForPool(atCap)
	if cap(atCap.mask.Pix) != maxPooledMaskPix || cap(atCap.uGrid.edges) != maxPooledGridEdges ||
		cap(atCap.uLocalEdges) != maxPooledScratchLarge || cap(atCap.uActive) != maxPooledScratchMedium ||
		cap(atCap.uYs) != maxPooledScratchFloat || cap(atCap.uSlab) != maxPooledScratchLarge ||
		cap(atCap.uCrossings) != maxPooledScratchLarge {
		t.Fatal("at-cap buffers unexpectedly dropped")
	}
	putScratch(atCap)

	// 2. At cap+1: oversized backing arrays must be released (set to nil).
	overCap := &scratch{
		buf:          make([]Pt, 0, maxPooledScratchPts+1),
		tmp:          make([]Pt, 0, maxPooledScratchPts+1),
		mask:         image.Alpha{Pix: make([]byte, maxPooledMaskPix+1), Stride: 513, Rect: image.Rect(0, 0, 513, 512)},
		rowDiff:      make([]float64, 0, maxPooledScratchSmall+1),
		eoEdges:      make([]eoEdge, 0, maxPooledScratchLarge+1),
		eoBuckets:    make([]int, 0, maxPooledScratchSmall+1),
		eoNext:       make([]int, 0, maxPooledScratchLarge+1),
		eoActive:     make([]int, 0, maxPooledScratchLarge+1),
		eoYs:         make([]float64, 0, maxPooledScratchFloat+1),
		uBuckets:     make([]int32, 0, maxPooledScratchSmall+1),
		uLeftBuckets: make([]int32, 0, maxPooledScratchSmall+1),
		uEdges:       make([]unionHybridEdge, 0, maxPooledScratchLarge+1),
		uNext:        make([]int32, 0, maxPooledScratchLarge+1),
		uLeftEvents:  make([]unionLeftEvent, 0, maxPooledScratchMedium+1),
		uLeftNext:    make([]int32, 0, maxPooledScratchMedium+1),
		uActive:      make([]unionActive, 0, maxPooledScratchMedium+1),
		uRowEvents:   make([]unionLeftEvent, 0, maxPooledScratchMedium+1),
		uYs:          make([]float64, 0, maxPooledScratchFloat+1),
		uSlab:        make([]unionSlabEdge, 0, maxPooledScratchLarge+1),
		uMinBot:      make([]float64, 0, maxPooledScratchFloat+1),
		uCrossings:   make([]unionCrossing, 0, maxPooledScratchLarge+1),
		uRowDiff:     make([]int64, 0, maxPooledScratchSmall+1),
		uLocalEdges:  make([]unionHybridEdge, 0, maxPooledScratchLarge+1),
		uLocalNext:   make([]int32, 0, maxPooledScratchLarge+1),
		uLocalEvs:    make([]unionLeftEvent, 0, maxPooledScratchMedium+1),
		uLocalEvNext: make([]int32, 0, maxPooledScratchMedium+1),
		uGrid: unionGrid{
			edges:     make([]unionHybridEdge, 0, maxPooledGridEdges+1),
			gridHeads: make([]int32, 0, unionMaxGridTiles+1),
			colHeads:  make([]int32, 0, unionMaxGridTiles+1),
			tileBase:  make([]int32, 0, unionMaxGridTiles+1),
			gridNext:  make([]int32, 0, maxPooledGridLinks+1),
			gridEdge:  make([]int32, 0, maxPooledGridLinks+1),
			colEvs:    make([]unionLeftEvent, 0, maxPooledGridLinks+1),
			colNext:   make([]int32, 0, maxPooledGridLinks+1),
		},
	}
	trimScratchForPool(overCap)
	if overCap.buf != nil || overCap.tmp != nil || overCap.mask.Pix != nil || overCap.mask.Stride != 0 ||
		overCap.uGrid.edges != nil || overCap.uGrid.gridHeads != nil || overCap.uGrid.gridEdge != nil ||
		overCap.uLocalEdges != nil || overCap.uActive != nil || overCap.uYs != nil ||
		overCap.uSlab != nil || overCap.uCrossings != nil || overCap.uRowDiff != nil {
		t.Fatal("over-cap scratch backing arrays were not nilled")
	}

	// Verify released scratch remains safe for subsequent rasterization before returning to pool.
	sq := &Shape{}
	sq.add(Pt{1, 1}, Pt{10, 1}, Pt{10, 10}, Pt{1, 10})
	cov := overCap.coverage(sq, nil, 0, 0, 12, 12)
	if cov.AlphaAt(5, 5).A != 255 || cov.AlphaAt(0, 0).A != 0 {
		t.Fatal("released scratch failed subsequent coverage")
	}
	putScratch(overCap)
}

func FuzzTilesDrawOrder(f *testing.F) {
	f.Add(uint64(1), uint64(2), int16(-15), int16(-9), uint8(3), true)
	f.Add(uint64(93), uint64(1217), int16(0), int16(0), uint8(5), false)
	f.Add(uint64(2026), uint64(1215), int16(-64), int16(13), uint8(4), true)
	f.Add(uint64(7), uint64(99), int16(33), int16(-41), uint8(2), false)

	f.Fuzz(func(t *testing.T, seedA, seedB uint64, oxRaw, oyRaw int16, stepsRaw uint8, withClip bool) {
		rng := rand.New(rand.NewPCG(seedA, seedB))
		ox := int(oxRaw)%128 - 32
		oy := int(oyRaw)%128 - 32
		w := 192 + rng.IntN(200)
		h := 192 + rng.IntN(200)
		r := image.Rect(ox, oy, ox+w, oy+h)

		// Build a dense shape exceeding minParallelEdges.
		nPts := 350 + rng.IntN(250)
		p := new(Path)
		for i := range nPts {
			x := float32(float64(ox) + 4 + float64(w-8)*float64(i)/float64(nPts-1))
			y := float32(float64(oy) + 4 + rng.Float64()*float64(h-8))
			if i == 0 {
				p.MoveTo(x, y)
			} else {
				p.LineTo(x, y)
			}
		}
		op := Operation{
			Path:      p,
			Transform: Transform{Scale: 1},
			Tolerance: 0.25,
			Stroke:    &StrokeStyle{Width: 2.5, Join: JoinRound, Cap: CapRound},
		}
		s, ok := op.Shape()
		if !ok {
			return
		}
		var clips [][]Pt
		if withClip {
			clips = [][]Pt{{
				{float64(ox + 10), float64(oy + 10)},
				{float64(ox + w - 10), float64(oy + 20)},
				{float64(ox + w - 20), float64(oy + h - 10)},
				{float64(ox + 15), float64(oy + h - 25)},
			}}
		}

		// Collect a sequence of sub-rectangles to expose tiles incrementally.
		nSteps := 2 + int(stepsRaw%6)
		rects := make([]image.Rectangle, nSteps+1)
		for k := range nSteps {
			x0 := ox + rng.IntN(max(1, w-1))
			y0 := oy + rng.IntN(max(1, h-1))
			x1 := x0 + 1 + rng.IntN(max(1, ox+w-x0))
			y1 := y0 + 1 + rng.IntN(max(1, oy+h-y0))
			rects[k] = image.Rect(x0, y0, x1, y1)
		}
		rects[nSteps] = r

		runSeq := func(procs int) ([][]tileTraceEvent, []int, int) {
			prev := runtime.GOMAXPROCS(procs)
			defer runtime.GOMAXPROCS(prev)
			tl := NewTilesClipped(s, r, clips)
			traces := make([][]tileTraceEvent, len(rects))
			counts := make([]int, len(rects))
			for step, sr := range rects {
				counts[step] = tl.Draw(sr, func(i int, at image.Point, m *image.Alpha) {
					traces[step] = append(traces[step], tileTraceEvent{
						i:     i,
						at:    at,
						pix:   slices.Clone(m.Pix),
						todo:  tl.todo,
						bytes: tl.Bytes(),
						fixed: tl.fixed,
					})
				})
				// Repeat draw on the same rect must rasterize 0 new tiles.
				if again := tl.Draw(sr, func(int, image.Point, *image.Alpha) {}); again != 0 {
					t.Fatalf("repeat draw rasterized %d tiles", again)
				}
			}
			b := tl.Bytes()
			tl.Discard()
			return traces, counts, b
		}

		sTraces, sCounts, sBytes := runSeq(1)
		pTraces, pCounts, pBytes := runSeq(8)
		if pBytes != sBytes || !slices.Equal(pCounts, sCounts) {
			t.Fatalf("bytes/counts mismatch: bytes=%d/%d counts=%v/%v", pBytes, sBytes, pCounts, sCounts)
		}
		for step := range sTraces {
			if len(pTraces[step]) != len(sTraces[step]) {
				t.Fatalf("step %d len mismatch: %d vs %d", step, len(pTraces[step]), len(sTraces[step]))
			}
			for k := range sTraces[step] {
				a, b := sTraces[step][k], pTraces[step][k]
				if a.i != b.i || a.at != b.at || a.todo != b.todo || a.bytes != b.bytes || !bytes.Equal(a.pix, b.pix) {
					t.Fatalf("step %d cb %d mismatch", step, k)
				}
			}
		}

		// Also verify partial Draw + Discard drops grid cleanly.
		prev := runtime.GOMAXPROCS(4)
		defer runtime.GOMAXPROCS(prev)
		tlPart := NewTilesClipped(s, r, clips)
		tlPart.Draw(rects[0], func(int, image.Point, *image.Alpha) {})
		tlPart.Discard()
		if tlPart.grid != nil {
			t.Fatal("Discard left non-nil grid")
		}
	})
}
