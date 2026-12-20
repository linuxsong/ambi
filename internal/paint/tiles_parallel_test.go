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
	"time"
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
		// Descending X order prevents X-monotone fast-path classification so
		// this helper always builds a unionGrid with exact targetEdges.
		x := 238.0 - 230.0*float64(k)/float64(max(1, pairCount))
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
	// elStroke spans 10 touched tiles (27 allocs / 31,720 B on 1c15c5f; a reference
	// 11-tile geometry reports 28 allocs because each non-empty tile adds 2 allocs: Alpha + Pix).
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

		// 5b-2. Exact 8-way (16744/16745) and 2-way (87852/87853) cell edge boundaries
		// derived directly from exact planParallelWorkspace confirming worker transitions (8->7 and 2->1 serial fallback).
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
			{16743, true, 8},
			{16744, true, 8},
			{16745, true, 7},
			{87852, true, 2},
			{87853, false, 1},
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

		// 5e. Single-threaded Coverage() and global-vs-batch prealloc cold-start check:
		// Coverage must stay unchanged in allocs/B/op, and batchWorkerLimit on a distributed
		// 2,016-pt wave must size workers to per-cell edges rather than global edge count.
		if !skipAllocs {
			covShape, covRect := makeEllipseShape129()
			cS1, cB1 := measureStableMallocs(1, 30, covShape, covRect, func() {
				Coverage(covShape, covRect)
			})
			cS8, cB8 := measureStableMallocs(8, 30, covShape, covRect, func() {
				Coverage(covShape, covRect)
			})
			t.Logf("129-pt Coverage(): procs=1 (%.2f, %.0f B) procs=8 (%.2f, %.0f B)", cS1, cB1, cS8, cB8)
			if cS8 > cS1 || cB8 > cB1 {
				t.Fatalf("Coverage regression under GOMAXPROCS=8: (%.2f, %.0f B) vs procs=1 (%.2f, %.0f B)",
					cS8, cB8, cS1, cB1)
			}
		}

		distShape := makeDenseGridTestShape(12_000, 8, 8, 2000, 120)
		distRect := image.Rect(0, 0, 2048, 128)
		tlDist := NewTiles(distShape, distRect)
		if tlDist.grid == nil || len(tlDist.grid.edges) < 10_000 {
			t.Fatalf("expected >= 10k global edges in distributed wave, got %d", len(tlDist.grid.edges))
		}
		var distJobs []tileJob
		for k := range 2 {
			for _, sp := range tlDist.spans[tlDist.rows[k]:tlDist.rows[k+1]] {
				for c := sp.c0; c <= sp.c1 && len(distJobs) < maxParTileBatch; c++ {
					distJobs = append(distJobs, tileJob{i: sp.first + c - sp.c0, k: k, c: c})
				}
			}
		}
		_, distPlan := tlDist.batchWorkerLimit(distJobs)
		globalEst := planParallelWorkspace(len(tlDist.grid.edges), len(tlDist.grid.colEvs), 0)
		if distPlan.main.bytes >= globalEst.main.bytes/2 {
			t.Fatalf("batchWorkerLimit over-allocated global edges instead of per-cell max: batch=%d, global=%d",
				distPlan.main.bytes, globalEst.main.bytes)
		}
		tlDist.Discard()
	}
}

type parFieldRecord struct {
	name string
	addr uintptr
	cap  int
}

// parSyncBarrier coordinates N concurrent worker checkpoints safely on both completion
// and timeout: the first timeout marks canceled and wakes all waiting goroutines before
// any latecomer can summarize shared state, preventing post-timeout test data races.
type parSyncBarrier struct {
	mu       sync.Mutex
	target   int
	arrived  int
	closed   bool
	canceled bool
	doneCh   chan struct{}
}

func newParSyncBarrier(target int) *parSyncBarrier {
	return &parSyncBarrier{
		target: target,
		doneCh: make(chan struct{}),
	}
}

func (b *parSyncBarrier) await(timeout time.Duration, onAllArrived func()) bool {
	b.mu.Lock()
	if b.canceled || b.closed {
		b.mu.Unlock()
		return false
	}
	b.arrived++
	if b.arrived == b.target {
		b.closed = true
		if onAllArrived != nil {
			onAllArrived()
		}
		close(b.doneCh)
		b.mu.Unlock()
		return true
	}
	ch := b.doneCh
	b.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		b.mu.Lock()
		c := b.canceled
		b.mu.Unlock()
		return !c
	case <-timer.C:
		b.mu.Lock()
		if !b.closed {
			b.closed = true
			b.canceled = true
			close(b.doneCh)
		}
		c := b.canceled
		b.mu.Unlock()
		return !c
	}
}

func (b *parSyncBarrier) cancel() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		b.canceled = true
		close(b.doneCh)
	}
	b.mu.Unlock()
}

func TestTilesParallelSyncBarrierTimeoutRace(t *testing.T) {
	const workers = 32
	bar := newParSyncBarrier(workers)
	shared := make([]*scratch, workers-1)
	for i := range shared {
		shared[i] = &scratch{uYs: make([]float64, 0, 16)}
	}
	var summaryCalls atomic.Int32
	var okCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers - 1 {
		go func(idx int) {
			defer wg.Done()
			if bar.await(5*time.Millisecond, func() { summaryCalls.Add(1) }) {
				okCount.Add(1)
			}
			// Mutate slices immediately after timeout wakeup to simulate concurrent worker writeback.
			s := shared[idx]
			s.uYs = append(s.uYs, float64(idx))
			s.uLocalEvs = nil
		}(i)
	}
	go func() {
		defer wg.Done()
		time.Sleep(30 * time.Millisecond)
		if bar.await(5*time.Millisecond, func() {
			summaryCalls.Add(1)
			for _, s := range shared {
				_ = cap(s.uYs)
			}
		}) {
			okCount.Add(1)
		}
	}()
	wg.Wait()
	if summaryCalls.Load() != 0 || okCount.Load() != 0 {
		t.Fatalf("canceled barrier executed summary/ok unexpectedly: summary=%d ok=%d",
			summaryCalls.Load(), okCount.Load())
	}
}

func sliceBaseAddr[T any](s []T) uintptr {
	if cap(s) == 0 {
		return 0
	}
	return uintptr(unsafe.Pointer(unsafe.SliceData(s[:cap(s)])))
}

func snapshotScratchFields(sc *scratch) []parFieldRecord {
	if sc == nil {
		return nil
	}
	rec := func(name string, addr uintptr, c int) parFieldRecord {
		return parFieldRecord{name: name, addr: addr, cap: c}
	}
	return []parFieldRecord{
		rec("buf", sliceBaseAddr(sc.buf), cap(sc.buf)),
		rec("tmp", sliceBaseAddr(sc.tmp), cap(sc.tmp)),
		rec("mask.Pix", sliceBaseAddr(sc.mask.Pix), cap(sc.mask.Pix)),
		rec("rowDiff", sliceBaseAddr(sc.rowDiff), cap(sc.rowDiff)),
		rec("eoEdges", sliceBaseAddr(sc.eoEdges), cap(sc.eoEdges)),
		rec("eoBuckets", sliceBaseAddr(sc.eoBuckets), cap(sc.eoBuckets)),
		rec("eoNext", sliceBaseAddr(sc.eoNext), cap(sc.eoNext)),
		rec("eoActive", sliceBaseAddr(sc.eoActive), cap(sc.eoActive)),
		rec("eoYs", sliceBaseAddr(sc.eoYs), cap(sc.eoYs)),
		rec("uGrid.edges", sliceBaseAddr(sc.uGrid.edges), cap(sc.uGrid.edges)),
		rec("uGrid.gridHeads", sliceBaseAddr(sc.uGrid.gridHeads), cap(sc.uGrid.gridHeads)),
		rec("uGrid.colHeads", sliceBaseAddr(sc.uGrid.colHeads), cap(sc.uGrid.colHeads)),
		rec("uGrid.tileBase", sliceBaseAddr(sc.uGrid.tileBase), cap(sc.uGrid.tileBase)),
		rec("uGrid.gridNext", sliceBaseAddr(sc.uGrid.gridNext), cap(sc.uGrid.gridNext)),
		rec("uGrid.gridEdge", sliceBaseAddr(sc.uGrid.gridEdge), cap(sc.uGrid.gridEdge)),
		rec("uGrid.colEvs", sliceBaseAddr(sc.uGrid.colEvs), cap(sc.uGrid.colEvs)),
		rec("uGrid.colNext", sliceBaseAddr(sc.uGrid.colNext), cap(sc.uGrid.colNext)),
		rec("uBuckets", sliceBaseAddr(sc.uBuckets), cap(sc.uBuckets)),
		rec("uLeftBuckets", sliceBaseAddr(sc.uLeftBuckets), cap(sc.uLeftBuckets)),
		rec("uEdges", sliceBaseAddr(sc.uEdges), cap(sc.uEdges)),
		rec("uNext", sliceBaseAddr(sc.uNext), cap(sc.uNext)),
		rec("uLeftEvents", sliceBaseAddr(sc.uLeftEvents), cap(sc.uLeftEvents)),
		rec("uLeftNext", sliceBaseAddr(sc.uLeftNext), cap(sc.uLeftNext)),
		rec("uActive", sliceBaseAddr(sc.uActive), cap(sc.uActive)),
		rec("uRowEvents", sliceBaseAddr(sc.uRowEvents), cap(sc.uRowEvents)),
		rec("uYs", sliceBaseAddr(sc.uYs), cap(sc.uYs)),
		rec("uSlab", sliceBaseAddr(sc.uSlab), cap(sc.uSlab)),
		rec("uMinBot", sliceBaseAddr(sc.uMinBot), cap(sc.uMinBot)),
		rec("uCrossings", sliceBaseAddr(sc.uCrossings), cap(sc.uCrossings)),
		rec("uRowDiff", sliceBaseAddr(sc.uRowDiff), cap(sc.uRowDiff)),
		rec("uLocalEdges", sliceBaseAddr(sc.uLocalEdges), cap(sc.uLocalEdges)),
		rec("uLocalNext", sliceBaseAddr(sc.uLocalNext), cap(sc.uLocalNext)),
		rec("uLocalEvs", sliceBaseAddr(sc.uLocalEvs), cap(sc.uLocalEvs)),
		rec("uLocalEvNext", sliceBaseAddr(sc.uLocalEvNext), cap(sc.uLocalEvNext)),
		rec("wSlabIn", sliceBaseAddr(sc.wSlabIn), cap(sc.wSlabIn)),
		rec("wLeftDelta", sliceBaseAddr(sc.wLeftDelta), cap(sc.wLeftDelta)),
		rec("wEdgeDelta", sliceBaseAddr(sc.wEdgeDelta), cap(sc.wEdgeDelta)),
		rec("wSnapDiff", sliceBaseAddr(sc.wSnapDiff), cap(sc.wSnapDiff)),
		rec("wEdgeK0", sliceBaseAddr(sc.wEdgeK0), cap(sc.wEdgeK0)),
		rec("wEdgeK1", sliceBaseAddr(sc.wEdgeK1), cap(sc.wEdgeK1)),
		rec("wEdgeNext", sliceBaseAddr(sc.wEdgeNext), cap(sc.wEdgeNext)),
		rec("wWinHead", sliceBaseAddr(sc.wWinHead), cap(sc.wWinHead)),
		rec("wWinActive", sliceBaseAddr(sc.wWinActive), cap(sc.wWinActive)),
		rec("wCandEdges", sliceBaseAddr(sc.wCandEdges), cap(sc.wCandEdges)),
		rec("wCompEdges", sliceBaseAddr(sc.wCompEdges), cap(sc.wCompEdges)),
		rec("wEdgeB0", sliceBaseAddr(sc.wEdgeB0), cap(sc.wEdgeB0)),
		rec("wEdgeLo", sliceBaseAddr(sc.wEdgeLo), cap(sc.wEdgeLo)),
		rec("wEdgeHi", sliceBaseAddr(sc.wEdgeHi), cap(sc.wEdgeHi)),
		rec("wMaxRight", sliceBaseAddr(sc.wMaxRight), cap(sc.wMaxRight)),
		rec("wBucketComp", sliceBaseAddr(sc.wBucketComp), cap(sc.wBucketComp)),
		rec("wCompRemap", sliceBaseAddr(sc.wCompRemap), cap(sc.wCompRemap)),
		rec("wComps", sliceBaseAddr(sc.wComps), cap(sc.wComps)),
	}
}

func assertExactScratchFieldsMatch(t *testing.T, context string, base, cur []parFieldRecord) {
	t.Helper()
	if len(base) != len(cur) {
		t.Fatalf("%s: field count mismatch %d vs %d", context, len(base), len(cur))
	}
	for i := range base {
		if base[i] != cur[i] {
			t.Fatalf("%s: field %s mutated/reallocated: before={addr=%#x, cap=%d}, after={addr=%#x, cap=%d}",
				context, base[i].name, base[i].addr, base[i].cap, cur[i].addr, cur[i].cap)
		}
	}
}

func assertPlanFieldsExact(t *testing.T, context string, sc *scratch, p rowsWorkspacePlan, isClip bool) {
	t.Helper()
	if got := scratchCapBytes(sc); got != p.bytes {
		t.Fatalf("%s: scratchCapBytes=%d, want exact plan %d", context, got, p.bytes)
	}
	checkCap := func(name string, got, want int) {
		if got != want {
			t.Fatalf("%s: field %s cap=%d, want %d", context, name, got, want)
		}
	}
	checkCap("mask.Pix", cap(sc.mask.Pix), p.maskCap)
	checkCap("uRowDiff", cap(sc.uRowDiff), p.rowDiffCap)
	if isClip {
		checkCap("uLocalEdges", cap(sc.uLocalEdges), 0)
		checkCap("uLocalNext", cap(sc.uLocalNext), 0)
		checkCap("uLocalEvs", cap(sc.uLocalEvs), 0)
		checkCap("uLocalEvNext", cap(sc.uLocalEvNext), 0)
		checkCap("uBuckets", cap(sc.uBuckets), p.bucketCap)
		checkCap("uLeftBuckets", cap(sc.uLeftBuckets), p.bucketCap)
		checkCap("uEdges", cap(sc.uEdges), p.edgeCap)
		checkCap("uNext", cap(sc.uNext), p.edgeCap)
		checkCap("uLeftEvents", cap(sc.uLeftEvents), p.evCap)
		checkCap("uLeftNext", cap(sc.uLeftNext), p.evCap)
	} else {
		checkCap("uBuckets", cap(sc.uBuckets), 0)
		checkCap("uLeftBuckets", cap(sc.uLeftBuckets), 0)
		checkCap("uEdges", cap(sc.uEdges), 0)
		checkCap("uNext", cap(sc.uNext), 0)
		checkCap("uLeftEvents", cap(sc.uLeftEvents), 0)
		checkCap("uLeftNext", cap(sc.uLeftNext), 0)
		checkCap("uLocalEdges", cap(sc.uLocalEdges), p.edgeCap)
		checkCap("uLocalNext", cap(sc.uLocalNext), p.edgeCap)
		checkCap("uLocalEvs", cap(sc.uLocalEvs), p.evCap)
		checkCap("uLocalEvNext", cap(sc.uLocalEvNext), p.evCap)
	}
	checkCap("uActive", cap(sc.uActive), p.activeCap)
	checkCap("uRowEvents", cap(sc.uRowEvents), p.evCap)
	checkCap("uSlab", cap(sc.uSlab), p.activeCap)
	checkCap("uMinBot", cap(sc.uMinBot), p.activeCap)
	checkCap("uCrossings", cap(sc.uCrossings), p.crossingCap)
	checkCap("uYs", cap(sc.uYs), p.ysCap)
	checkCap("wSlabIn", cap(sc.wSlabIn), p.winSlabsCap)
	checkCap("wLeftDelta", cap(sc.wLeftDelta), p.winDeltaCap)
	checkCap("wEdgeDelta", cap(sc.wEdgeDelta), p.winDeltaCap)
	checkCap("wWinHead", cap(sc.wWinHead), p.winHeadCap)
	checkCap("wEdgeK0", cap(sc.wEdgeK0), p.winEdgeCap)
	checkCap("wEdgeK1", cap(sc.wEdgeK1), p.winEdgeCap)
	checkCap("wEdgeNext", cap(sc.wEdgeNext), p.winEdgeCap)
	checkCap("wEdgeB0", cap(sc.wEdgeB0), p.winEdgeCap)
	checkCap("wCompEdges", cap(sc.wCompEdges), p.winEdgeCap)
	checkCap("wWinActive", cap(sc.wWinActive), p.winEdgeCap)
	checkCap("wCandEdges", cap(sc.wCandEdges), p.winEdgeCap)
	checkCap("wEdgeLo", cap(sc.wEdgeLo), p.winEdgeCap)
	checkCap("wEdgeHi", cap(sc.wEdgeHi), p.winEdgeCap)
	checkCap("wSnapDiff", cap(sc.wSnapDiff), p.winSnapDiffCap)
	checkCap("wMaxRight", cap(sc.wMaxRight), p.winBucketCap)
	checkCap("wBucketComp", cap(sc.wBucketComp), p.winBucketCap)
	checkCap("wCompRemap", cap(sc.wCompRemap), p.winBucketCap)
	checkCap("wComps", cap(sc.wComps), p.winBucketCap)
}

func makeT1ShapeAndClip() (*Shape, [][]Pt, image.Rectangle, image.Rectangle) {
	sh := &Shape{}
	for range 11_670 {
		sh.add(Pt{8, 8.5}, Pt{4216, 8.5}, Pt{4216, 64}, Pt{8, 64})
	}
	clips := [][]Pt{{{0, 8.25}, {4224, 8.25}, {4224, 64}, {0, 64}}}
	region := image.Rect(0, 0, 4224, 64)
	drawRect := image.Rect(64, 0, 4160, 64)
	return sh, clips, region, drawRect
}

func makeT2Shape() (*Shape, image.Rectangle, image.Rectangle) {
	sh := &Shape{}
	for range 14_336 {
		sh.add(Pt{8, 8}, Pt{2168, 8}, Pt{2168, 72.5}, Pt{8, 72.5})
	}
	sh.add(Pt{8, 72.5}, Pt{2168, 72.5}, Pt{2168, 128}, Pt{8, 128})
	region := image.Rect(0, 0, 2176, 128)
	drawRect := image.Rect(64, 0, 2112, 128)
	return sh, region, drawRect
}

func TestTilesParallelExactPreallocPlan(t *testing.T) {
	// 1. Overflow, negative, empty/invalid clip guards.
	if pNeg := planRowsWorkspace(-1, 0, false); pNeg.bytes <= maxParWorkspaceBytes {
		t.Fatalf("negative maxEdges plan must saturate > 32 MiB, got %d", pNeg.bytes)
	}
	if pEvNeg := planRowsWorkspace(0, -1, false); pEvNeg.bytes <= maxParWorkspaceBytes {
		t.Fatalf("negative maxEvs plan must saturate > 32 MiB, got %d", pEvNeg.bytes)
	}
	if pHuge := planRowsWorkspace(maxParWorkspaceBytes/8+1, 0, false); pHuge.bytes <= maxParWorkspaceBytes {
		t.Fatalf("oversized maxEdges plan must saturate > 32 MiB, got %d", pHuge.bytes)
	}
	if pClipOverflow := planParallelWorkspace(1400, 0, 210_000); pClipOverflow.totalBytes() <= maxParWorkspaceBytes {
		t.Fatalf("oversized clip plan must saturate > 32 MiB, got %d", pClipOverflow.totalBytes())
	}
	for _, invalidV := range []int{0, -1} {
		if cp := planRowsWorkspace(invalidV, invalidV, true); cp != (rowsWorkspacePlan{}) {
			t.Fatalf("invalid clip vertices %d must return zero plan, got %+v", invalidV, cp)
		}
	}

	// 2. Exact field byte formula checks matching confirmed architecture equations.
	pMainT1 := planRowsWorkspace(0, 11_670, false)
	wantMainT1 := TileSize*TileSize + (TileSize+2)*8 +
		11_670*(2*int(unsafe.Sizeof(unionLeftEvent{}))+4) + 11_672*8
	if pMainT1.bytes != wantMainT1 || pMainT1.edgeCap != 0 || pMainT1.crossingCap != 0 || pMainT1.winSlabsCap != 0 {
		t.Fatalf("T1 main plan mismatch: got=%+v wantBytes=%d", pMainT1, wantMainT1)
	}
	pClipT1 := planRowsWorkspace(4, 4, true)
	wantClipT1 := TileSize*TileSize + (TileSize+2)*8 + 2*TileSize*4 +
		4*(int(unsafe.Sizeof(unionHybridEdge{}))+4+int(unsafe.Sizeof(unionLeftEvent{}))+4+
			int(unsafe.Sizeof(unionActive{}))+int(unsafe.Sizeof(unionLeftEvent{}))+
			int(unsafe.Sizeof(unionSlabEdge{}))+8) +
		3*int(unsafe.Sizeof(unionCrossing{})) + 14*8
	if pClipT1.bytes != wantClipT1 || pClipT1.crossingCap != 3 || pClipT1.ysCap != 14 {
		t.Fatalf("T1 clip plan mismatch: got=%+v wantBytes=%d", pClipT1, wantClipT1)
	}
	if 64*(pMainT1.bytes+pClipT1.bytes) > maxParWorkspaceBytes {
		t.Fatalf("64-way T1 plan exceeded 32 MiB: %d", 64*(pMainT1.bytes+pClipT1.bytes))
	}
	pMainT2 := planRowsWorkspace(0, 14_337, false)
	wantMainT2 := TileSize*TileSize + (TileSize+2)*8 +
		14_337*(2*int(unsafe.Sizeof(unionLeftEvent{}))+4) + 14_339*8
	if pMainT2.bytes != wantMainT2 || 32*pMainT2.bytes > maxParWorkspaceBytes {
		t.Fatalf("T2 plan mismatch: got=%d want=%d, 32x=%d", pMainT2.bytes, wantMainT2, 32*pMainT2.bytes)
	}

	// 3. E > maxWinEdges must still reserve window buffers up to maxWinEdges so sub-bands can enter winAdmit safely.
	pBigE := planRowsWorkspace(40_000, 10, false)
	if pBigE.bytes > maxParWorkspaceBytes {
		t.Fatalf("40k edges should fit single worker budget, got %d", pBigE.bytes)
	}
	if pBigE.winEdgeCap != maxWinEdges || pBigE.winSlabsCap != maxWinSlabs {
		t.Fatalf("E=40000 dropped window buffers: winEdgeCap=%d winSlabsCap=%d", pBigE.winEdgeCap, pBigE.winSlabsCap)
	}

	// 4. prepareParScratch clears mismatched caps first and hits exact field caps for both roles.
	for _, tc := range []struct {
		name   string
		edges  int
		evs    int
		isClip bool
	}{
		{"main_zero", 0, 0, false},
		{"main_events_only", 0, 11_670, false},
		{"main_windowed", 1400, 12, false},
		{"clip_quad", 4, 4, true},
		{"clip_windowed", 240, 240, true},
	} {
		p := planRowsWorkspace(tc.edges, tc.evs, tc.isClip)
		dirty := &scratch{
			buf:         make([]Pt, 0, 123),
			uGrid:       unionGrid{edges: make([]unionHybridEdge, 0, 500)},
			eoEdges:     make([]eoEdge, 0, 300),
			uLocalEdges: make([]unionHybridEdge, 0, max(1, tc.edges+7)),
			uLocalEvs:   make([]unionLeftEvent, 0, max(1, tc.evs+11)),
			uEdges:      make([]unionHybridEdge, 0, 777),
			uYs:         make([]float64, 0, 9999),
			wSlabIn:     make([]int, 0, 5000),
			mask:        image.Alpha{Pix: make([]byte, TileSize*TileSize+1)},
			uRowDiff:    make([]int64, 0, TileSize+3),
		}
		prepareParScratch(dirty, p, tc.isClip)
		assertPlanFieldsExact(t, tc.name+"/dirty", dirty, p, tc.isClip)

		// Repeating prepareParScratch with the same plan must keep all slice base pointers intact (0 allocs).
		before := snapshotScratchFields(dirty)
		prepareParScratch(dirty, p, tc.isClip)
		after := snapshotScratchFields(dirty)
		assertExactScratchFieldsMatch(t, tc.name+"/repeat", before, after)

		// Zero or over-budget plan clears all fields cleanly.
		prepareParScratch(dirty, rowsWorkspacePlan{}, tc.isClip)
		if scratchCapBytes(dirty) != 0 {
			t.Fatalf("%s: empty plan left %d B", tc.name, scratchCapBytes(dirty))
		}
	}
	prepareParScratch(nil, pMainT1, false)
}

func TestTilesParallelT1Clipped64Way(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(64)
	defer runtime.GOMAXPROCS(prev)

	sh, clips, region, drawRect := makeT1ShapeAndClip()
	tl := NewTilesClipped(sh, region, clips)
	defer tl.Discard()

	jobs := make([]tileJob, 64)
	for c := range 64 {
		jobs[c] = tileJob{i: int32(c + 1), k: 0, c: int32(c + 1)}
	}
	workers, plan := tl.batchWorkerLimit(jobs)
	if workers != 64 || 64*plan.totalBytes() > maxParWorkspaceBytes {
		t.Fatalf("T1 admission failed: workers=%d, 64*plan=%d (> %d)",
			workers, 64*plan.totalBytes(), maxParWorkspaceBytes)
	}

	type trackedWS struct {
		isClip bool
		base   []parFieldRecord
	}
	var mu sync.Mutex
	active := make(map[*scratch]trackedWS, 128)
	var getMain, getClip, putMain, putClip, beforeClipTile int
	var maxObservedLive, maxDistinctAtBarrier int
	var errList []string
	recordErr := func(msg string) {
		mu.Lock()
		errList = append(errList, msg)
		mu.Unlock()
	}

	clipBarrier := newParSyncBarrier(64)
	defer clipBarrier.cancel()

	defer func() { testParScratchHook = nil }()
	testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, tileIdx int32) {
		switch stage {
		case parStageAfterGet:
			if b := scratchCapBytes(sc); b > TileSize*TileSize+(TileSize+2)*8 {
				recordErr("pooled parScratch exceeded 4,624 B upon Get()")
			}
			mu.Lock()
			if isClip {
				getClip++
			} else {
				getMain++
			}
			mu.Unlock()
		case parStageAfterPrepare:
			wantPlan := plan.main
			if isClip {
				wantPlan = plan.clip
			}
			if scratchCapBytes(sc) != wantPlan.bytes {
				recordErr("afterPrepare scratchCapBytes mismatch")
			}
			mu.Lock()
			active[sc] = trackedWS{isClip: isClip, base: snapshotScratchFields(sc)}
			mu.Unlock()
		case parStageBeforeTile:
			if !isClip {
				return
			}
			// Hold all 64 workers simultaneously right before clip rasterization while every
			// worker still owns both its main and clip scratch (128 distinct live workspaces).
			ok := clipBarrier.await(15*time.Second, func() {
				mu.Lock()
				sum := 0
				for s := range active {
					sum += scratchCapBytes(s)
				}
				if sum > maxObservedLive {
					maxObservedLive = sum
				}
				if len(active) > maxDistinctAtBarrier {
					maxDistinctAtBarrier = len(active)
				}
				mu.Unlock()
			})
			if !ok {
				recordErr("T1 clip barrier timed out or canceled")
				return
			}
			mu.Lock()
			beforeClipTile++
			mu.Unlock()
		case parStageAfterTile:
			mu.Lock()
			tw := active[sc]
			cur := snapshotScratchFields(sc)
			for i := range tw.base {
				if tw.base[i] != cur[i] {
					errList = append(errList, "T1 field reallocated during tile: "+tw.base[i].name)
					break
				}
			}
			mu.Unlock()
		case parStageBeforePut:
			mu.Lock()
			if tw, ok := active[sc]; ok {
				cur := snapshotScratchFields(sc)
				for i := range tw.base {
					if tw.base[i] != cur[i] {
						errList = append(errList, "T1 field mutated before Put: "+tw.base[i].name)
						break
					}
				}
			}
			mu.Unlock()
		case parStageAfterTrim:
			if b := scratchCapBytes(sc); b > TileSize*TileSize+(TileSize+2)*8 {
				recordErr("afterTrim exceeded 4,624 B")
			}
			mu.Lock()
			if tw, ok := active[sc]; ok {
				if tw.isClip {
					putClip++
				} else {
					putMain++
				}
				delete(active, sc)
			}
			mu.Unlock()
		}
	}

	parPix := make(map[image.Point][]byte, 64)
	nPar := tl.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		parPix[at] = slices.Clone(m.Pix)
	})
	testParScratchHook = nil

	if len(errList) > 0 {
		t.Fatalf("T1 hook errors: %v", errList)
	}
	if nPar != 64 || getMain != 64 || getClip != 64 || putMain != 64 || putClip != 64 || beforeClipTile != 64 {
		t.Fatalf("T1 balanced hook count mismatch: n=%d get=(%d,%d) put=(%d,%d) clipTile=%d",
			nPar, getMain, getClip, putMain, putClip, beforeClipTile)
	}
	if maxDistinctAtBarrier != 128 || maxObservedLive != 64*plan.totalBytes() || maxObservedLive > maxParWorkspaceBytes {
		t.Fatalf("T1 live barrier check failed: distinct=%d observed=%d want=%d (<= %d)",
			maxDistinctAtBarrier, maxObservedLive, 64*plan.totalBytes(), maxParWorkspaceBytes)
	}

	// Verify pixel equivalence vs serial execution.
	runtime.GOMAXPROCS(1)
	tlSer := NewTilesClipped(sh, region, clips)
	defer tlSer.Discard()
	nSer := tlSer.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		got, ok := parPix[at]
		if !ok || !bytes.Equal(got, m.Pix) {
			t.Fatalf("T1 output mismatch at %v (ok=%v)", at, ok)
		}
	})
	if nSer != 64 {
		t.Fatalf("T1 serial expected 64 tiles, got %d", nSer)
	}
	t.Logf("T1 64-way clipped barrier: distinct=%d liveTotal=%d (<= %d)",
		maxDistinctAtBarrier, maxObservedLive, maxParWorkspaceBytes)
}

func TestTilesParallelT2DualRoundDelayedWriteback(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(32)
	defer runtime.GOMAXPROCS(prev)

	sh, region, drawRect := makeT2Shape()
	tl := NewTiles(sh, region)
	defer tl.Discard()

	jobs := make([]tileJob, 0, 64)
	for k := range 2 {
		for _, sp := range tl.spans[tl.rows[k]:tl.rows[k+1]] {
			for c := max(sp.c0, 1); c <= min(sp.c1, 32); c++ {
				jobs = append(jobs, tileJob{i: sp.first + c - sp.c0, k: k, c: c})
			}
		}
	}
	workers, plan := tl.batchWorkerLimit(jobs)
	if len(jobs) != 64 || workers != 32 || 32*plan.totalBytes() > maxParWorkspaceBytes {
		t.Fatalf("T2 admission mismatch: jobs=%d workers=%d 32*plan=%d",
			len(jobs), workers, 32*plan.totalBytes())
	}

	type workerTrack struct {
		claims int
		base   []parFieldRecord
	}
	var mu sync.Mutex
	tracked := make(map[*scratch]*workerTrack, 32)
	var errList []string
	recordErr := func(msg string) {
		mu.Lock()
		errList = append(errList, msg)
		mu.Unlock()
	}

	r1Barrier := newParSyncBarrier(32)
	r2Barrier := newParSyncBarrier(32)
	defer func() {
		r1Barrier.cancel()
		r2Barrier.cancel()
	}()
	var r2ObservedBytes, r2Distinct int

	defer func() { testParScratchHook = nil }()
	testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, tileIdx int32) {
		switch stage {
		case parStageAfterPrepare:
			mu.Lock()
			tracked[sc] = &workerTrack{base: snapshotScratchFields(sc)}
			mu.Unlock()
		case parStageBeforeTile:
			mu.Lock()
			wt := tracked[sc]
			wt.claims++
			claimNo := wt.claims
			mu.Unlock()
			switch claimNo {
			case 1:
				if !r1Barrier.await(15*time.Second, nil) {
					recordErr("T2 round-1 barrier timed out or canceled")
				}
			case 2:
				ok := r2Barrier.await(15*time.Second, func() {
					mu.Lock()
					sum := 0
					for s, w := range tracked {
						if w.claims != 2 {
							errList = append(errList, "T2 round-2 unexpected claim count")
						}
						assertCur := snapshotScratchFields(s)
						for k := range w.base {
							if w.base[k] != assertCur[k] {
								errList = append(errList, "T2 round-2 pre-reallocation: "+w.base[k].name)
								break
							}
						}
						sum += scratchCapBytes(s)
					}
					r2ObservedBytes = sum
					r2Distinct = len(tracked)
					mu.Unlock()
				})
				if !ok {
					recordErr("T2 round-2 barrier timed out or canceled")
				}
			default:
				recordErr("T2 worker processed more than 2 tiles")
			}
		case parStageAfterTile:
			mu.Lock()
			wt := tracked[sc]
			cur := snapshotScratchFields(sc)
			for i := range wt.base {
				if wt.base[i] != cur[i] {
					errList = append(errList, "T2 backing array moved during tile: "+wt.base[i].name)
					break
				}
			}
			mu.Unlock()
		}
	}

	parPix := make(map[image.Point][]byte, 64)
	nPar := tl.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		parPix[at] = slices.Clone(m.Pix)
	})
	testParScratchHook = nil

	if len(errList) > 0 {
		t.Fatalf("T2 hook errors: %v", errList)
	}
	if nPar != 64 || r2Distinct != 32 || r2ObservedBytes != 32*plan.main.bytes || r2ObservedBytes > maxParWorkspaceBytes {
		t.Fatalf("T2 check failed: n=%d distinct=%d observed=%d want=%d (<= %d)",
			nPar, r2Distinct, r2ObservedBytes, 32*plan.main.bytes, maxParWorkspaceBytes)
	}
	for s, wt := range tracked {
		if wt.claims != 2 {
			t.Fatalf("T2 worker handled %d tiles, want 2", wt.claims)
		}
		if cap(s.uLocalEvs) != 0 || cap(s.uLocalEvNext) != 0 || cap(s.uRowEvents) != 0 || cap(s.uYs) != 0 {
			t.Fatalf("T2 pooled scratch did not clear event/ys buffers after trim")
		}
	}

	runtime.GOMAXPROCS(1)
	tlSer := NewTiles(sh, region)
	defer tlSer.Discard()
	nSer := tlSer.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		if !bytes.Equal(parPix[at], m.Pix) {
			t.Fatalf("T2 pixel mismatch vs serial at %v", at)
		}
	})
	if nSer != 64 {
		t.Fatalf("T2 serial expected 64 tiles, got %d", nSer)
	}
	t.Logf("T2 32-way x 64-tile dual-round: distinct=%d liveTotal=%d (<= %d)",
		r2Distinct, r2ObservedBytes, maxParWorkspaceBytes)
}

func makePolyClip(cx, cy, rx, ry float64, n int) []Pt {
	pts := make([]Pt, n)
	for i := range n {
		ang := 2 * math.Pi * float64(i) / float64(n)
		pts[i] = Pt{cx + rx*math.Cos(ang), cy + ry*math.Sin(ang)}
	}
	return pts
}

func TestTilesParallelT3MultiPolygonReuse(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(32)
	defer runtime.GOMAXPROCS(prev)

	sh := &Shape{}
	for range 1200 {
		sh.add(Pt{8, 8}, Pt{2168, 8}, Pt{2168, 128}, Pt{8, 128})
	}
	region := image.Rect(0, 0, 2176, 128)
	drawRect := image.Rect(64, 0, 2112, 128)
	clips := [][]Pt{
		{{32, 4}, {2144, 4}, {2144, 124}, {32, 124}},
		makePolyClip(1088, 64, 1080, 62, 240),
		{{48, 8}, {2128, 8}, {2128, 120}, {48, 120}},
		makePolyClip(1088, 64, 1070, 58, 240),
	}
	tl := NewTilesClipped(sh, region, clips)
	defer tl.Discard()
	if gotV := tl.clipVerts(); gotV != 240 {
		t.Fatalf("clipVerts = %d, want max individual polygon vertex count 240 (not sum)", gotV)
	}

	type trackedT3 struct {
		bytes int
		base  []parFieldRecord
	}
	var mu sync.Mutex
	active := make(map[*scratch]trackedT3, 64)
	var prepMain, prepClip, putTotal, maxLive int
	var errList []string

	// Hold the first two workers at their one-time main-scratch preparation so a
	// single fast worker cannot drain all 64 tiles before a peer starts.
	entryBarrier := newParSyncBarrier(2)
	defer entryBarrier.cancel()

	defer func() { testParScratchHook = nil }()
	testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, _ int32) {
		waitEntry := false
		mu.Lock()
		switch stage {
		case parStageAfterPrepare:
			if isClip {
				prepClip++
			} else {
				prepMain++
				waitEntry = prepMain <= 2
			}
			active[sc] = trackedT3{
				bytes: scratchCapBytes(sc),
				base:  snapshotScratchFields(sc),
			}
			sum := 0
			for _, v := range active {
				sum += v.bytes
			}
			if sum > maxLive {
				maxLive = sum
			}
		case parStageAfterTile:
			cur := snapshotScratchFields(sc)
			base := active[sc].base
			for i := range base {
				if base[i] != cur[i] {
					errList = append(errList, "T3 field reallocated across multi-poly tiles: "+base[i].name)
					break
				}
			}
		case parStageAfterTrim:
			if scratchCapBytes(sc) > TileSize*TileSize+(TileSize+2)*8 {
				errList = append(errList, "T3 afterTrim exceeded 4,624 B")
			}
			delete(active, sc)
			putTotal++
		}
		mu.Unlock()
		if waitEntry && !entryBarrier.await(5*time.Second, nil) {
			mu.Lock()
			errList = append(errList, "T3 parallel entry barrier timed out")
			mu.Unlock()
		}
	}

	parPix := make(map[image.Point][]byte, 64)
	nPar := tl.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		parPix[at] = slices.Clone(m.Pix)
	})
	testParScratchHook = nil

	if len(errList) > 0 {
		t.Fatalf("T3 hook errors: %v", errList)
	}
	if nPar != 64 || prepMain <= 1 || prepClip != prepMain ||
		putTotal != 2*prepMain || len(active) != 0 || maxLive > maxParWorkspaceBytes {
		t.Fatalf("T3 failed: n=%d prep=(%d,%d) put=%d active=%d maxLive=%d",
			nPar, prepMain, prepClip, putTotal, len(active), maxLive)
	}

	runtime.GOMAXPROCS(1)
	tlSer := NewTilesClipped(sh, region, clips)
	defer tlSer.Discard()
	nSer := tlSer.Draw(drawRect, func(_ int, at image.Point, m *image.Alpha) {
		if !bytes.Equal(parPix[at], m.Pix) {
			t.Fatalf("T3 pixel mismatch vs serial at %v", at)
		}
	})
	if nSer != 64 {
		t.Fatalf("T3 serial expected 64 tiles, got %d", nSer)
	}
}

func TestTilesParallelT4HistoryPoolIsolation(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}

	// 1. Deterministic trimParScratchForPool contract tests (not subject to sync.Pool eviction luck).
	trimParScratchForPool(nil)
	putParScratch(nil)

	// Valid base fields (exact 4096 mask.Pix + exact 66 uRowDiff) with large historical uGrid/uLocal*/w* must trim to 4,624 B.
	dirtyBaseOK := &scratch{
		mask:         image.Alpha{Pix: make([]byte, 0, TileSize*TileSize), Stride: 64, Rect: image.Rect(0, 0, 64, 64)},
		uRowDiff:     make([]int64, 0, TileSize+2),
		buf:          make([]Pt, 0, 256),
		tmp:          make([]Pt, 0, 256),
		rowDiff:      make([]float64, 0, 128),
		eoEdges:      make([]eoEdge, 0, 256),
		uGrid:        unionGrid{edges: make([]unionHybridEdge, 0, 46_000), colEvs: make([]unionLeftEvent, 0, 184_000)},
		uLocalEdges:  make([]unionHybridEdge, 0, 1024),
		uLocalEvs:    make([]unionLeftEvent, 0, 6656),
		uEdges:       make([]unionHybridEdge, 0, 1024),
		uLeftEvents:  make([]unionLeftEvent, 0, 1024),
		uActive:      make([]unionActive, 0, 1024),
		uRowEvents:   make([]unionLeftEvent, 0, 1024),
		uYs:          make([]float64, 0, 2048),
		uSlab:        make([]unionSlabEdge, 0, 1024),
		uMinBot:      make([]float64, 0, 1024),
		uCrossings:   make([]unionCrossing, 0, 1024),
		wSlabIn:      make([]int, 0, 1024),
		wLeftDelta:   make([]int, 0, 1024),
		wEdgeDelta:   make([]int, 0, 1024),
		wSnapDiff:    make([]int64, 0, 66),
		wEdgeK0:      make([]int32, 0, 1024),
		wWinHead:     make([]int32, 0, 128),
		wMaxRight:    make([]int32, 0, 258),
		wComps:       make([]winComp, 0, 258),
		uBuckets:     make([]int32, 0, 64),
		uLeftBuckets: make([]int32, 0, 64),
	}
	origMaskAddr := sliceBaseAddr(dirtyBaseOK.mask.Pix)
	origRowDiffAddr := sliceBaseAddr(dirtyBaseOK.uRowDiff)
	trimParScratchForPool(dirtyBaseOK)
	wantKeepBytes := TileSize*TileSize + (TileSize+2)*int(unsafe.Sizeof(int64(0)))
	if got := scratchCapBytes(dirtyBaseOK); got != wantKeepBytes {
		t.Fatalf("trimParScratchForPool kept %d B, want %d B", got, wantKeepBytes)
	}
	if sliceBaseAddr(dirtyBaseOK.mask.Pix) != origMaskAddr || sliceBaseAddr(dirtyBaseOK.uRowDiff) != origRowDiffAddr {
		t.Fatal("trimParScratchForPool failed to reuse exact fixed mask.Pix / uRowDiff backing arrays")
	}
	if dirtyBaseOK.uGrid.edges != nil || dirtyBaseOK.uLocalEvs != nil || dirtyBaseOK.wSlabIn != nil {
		t.Fatal("trimParScratchForPool left non-nil oversized slices")
	}

	// Non-exact base capacities (4096+1 or 66+1) must be discarded cleanly (0 B).
	dirtyOdd := &scratch{
		mask:     image.Alpha{Pix: make([]byte, 0, TileSize*TileSize+1)},
		uRowDiff: make([]int64, 0, TileSize+3),
		wComps:   make([]winComp, 0, 258),
	}
	trimParScratchForPool(dirtyOdd)
	if scratchCapBytes(dirtyOdd) != 0 {
		t.Fatalf("non-exact base fields were not released: %d B", scratchCapBytes(dirtyOdd))
	}

	// 2. Warm single-thread scratches pool heavily (23k rects) and ensure 64-way parScratches.Get()
	// stays strictly bounded from the very first nanosecond after Get().
	r23k := image.Rect(0, 0, 320, 256)
	rect23k := &Shape{}
	for range 23_000 {
		rect23k.add(Pt{8, 8}, Pt{312, 8}, Pt{312, 248}, Pt{8, 248})
	}
	var poolWG sync.WaitGroup
	poolWG.Add(8)
	for range 8 {
		go func() {
			defer poolWG.Done()
			if m := Coverage(rect23k, r23k); m == nil || m.AlphaAt(160, 128).A != 255 {
				t.Error("23k warm Coverage failed")
			}
		}()
	}
	poolWG.Wait()

	prev := runtime.GOMAXPROCS(64)
	defer runtime.GOMAXPROCS(prev)

	sh64 := &Shape{}
	for k := range 64 {
		baseX := float64(k*TileSize) + 24.1
		for i := range 9 {
			x0 := baseX + 0.01*float64(i)
			y0 := 0.01 + 0.01*float64(i)
			sh64.add(Pt{x0, y0}, Pt{x0 + 0.0001, y0}, Pt{x0 + 0.0001, 0.97 + 0.01*float64(i)}, Pt{x0, 0.97 + 0.01*float64(i)})
		}
	}
	r64 := image.Rect(0, 0, 64*TileSize, TileSize)

	sh1, clips1, reg1, draw1 := makeT1ShapeAndClip()
	plan1 := planParallelWorkspace(0, 11_670, 4)

	var mu sync.Mutex
	var maxGetMain, maxGetClip int
	var getMainHits, getClipHits atomic.Int64
	var getErr atomic.Bool
	defer func() { testParScratchHook = nil }()
	testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, _ int32) {
		if stage != parStageAfterGet {
			return
		}
		b := scratchCapBytes(sc)
		if b > wantKeepBytes {
			getErr.Store(true)
		}
		mu.Lock()
		if isClip {
			getClipHits.Add(1)
			if b > plan1.clip.bytes {
				getErr.Store(true)
			}
			if b > maxGetClip {
				maxGetClip = b
			}
		} else {
			getMainHits.Add(1)
			if b > maxGetMain {
				maxGetMain = b
			}
		}
		mu.Unlock()
	}
	for range 2 {
		tl1 := NewTilesClipped(sh1, reg1, clips1)
		n := tl1.Draw(draw1, func(int, image.Point, *image.Alpha) {})
		tl1.Discard()
		if n != 64 {
			t.Fatalf("T4 pass drew %d tiles, want 64", n)
		}
		tl64 := NewTiles(sh64, r64)
		n64 := tl64.Draw(r64, func(int, image.Point, *image.Alpha) {})
		tl64.Discard()
		if n64 != 64 {
			t.Fatalf("T4 zero-event pass drew %d tiles, want 64", n64)
		}
	}
	testParScratchHook = nil
	if getErr.Load() {
		t.Fatal("parScratches.Get() returned oversized scratch violating <= 4,624 B / plan invariant")
	}
	if getMainHits.Load() < 4 || getClipHits.Load() < 2 {
		t.Fatalf("T4 failed to exercise parallel parScratches.Get: mainHits=%d clipHits=%d",
			getMainHits.Load(), getClipHits.Load())
	}
	t.Logf("T4 pool isolation: mainHits=%d clipHits=%d maxGetMain=%d maxGetClip=%d (<= %d)",
		getMainHits.Load(), getClipHits.Load(), maxGetMain, maxGetClip, wantKeepBytes)
}

func TestTilesParallelT5InvalidClipZeroBorrow(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}

	// Direct applyClipPolys contract checks (empty preserves mask, invalid zeroes mask).
	for _, tc := range []struct {
		name      string
		clips     [][]Pt
		wantClear bool
	}{
		{"nil_clips", nil, false},
		{"empty_clips", [][]Pt{}, false},
		{"nil_poly", [][]Pt{nil}, true},
		{"deg_2pts", [][]Pt{{{0, 0}, {10, 10}}}, true},
		{"mixed_valid_invalid", [][]Pt{{{0, 0}, {64, 0}, {64, 64}, {0, 64}}, {{1, 1}, {2, 2}}}, true},
	} {
		mask := &image.Alpha{Pix: make([]byte, 64*64), Stride: 64, Rect: image.Rect(0, 0, 64, 64)}
		for i := range mask.Pix {
			mask.Pix[i] = 200
		}
		applyClipPolys(mask, tc.clips, 0, 0, 64, 64)
		for i, v := range mask.Pix {
			want := uint8(200)
			if tc.wantClear {
				want = 0
			}
			if v != want {
				t.Fatalf("applyClipPolys(%s) pixel %d = %d, want %d", tc.name, i, v, want)
			}
		}
	}

	// Parallel 5-way and 64-way compatibility + zero sc2 borrow tests.
	for _, cfg := range []struct {
		procs    int
		tilesX   int
		invalidC [][]Pt
	}{
		{5, 5, [][]Pt{nil}},
		{5, 5, [][]Pt{{{0, 0}, {10, 10}}}},
		{64, 64, [][]Pt{{{0, 0}, {300, 0}, {300, 64}, {0, 64}}, {}}},
	} {
		func() {
			prev := runtime.GOMAXPROCS(cfg.procs)
			defer runtime.GOMAXPROCS(prev)
			sh := makeDenseGridTestShape(600, 4, 4, float64(cfg.tilesX*TileSize-8), 56)
			reg := image.Rect(0, 0, cfg.tilesX*TileSize, TileSize)

			tlPar := NewTilesClipped(sh, reg, cfg.invalidC)
			wantTouched := cfg.tilesX
			if tlPar.Touched() != wantTouched || tlPar.Bytes() <= 0 || tlPar.clipVerts() != 0 {
				t.Fatalf("T5 invalid clip metadata mismatch (procs=%d): touched=%d bytes=%d clipV=%d",
					cfg.procs, tlPar.Touched(), tlPar.Bytes(), tlPar.clipVerts())
			}
			if !tlPar.shouldParallelDraw(0, 0, 0, int32(cfg.tilesX-1)) {
				t.Fatalf("T5 invalid clip (procs=%d) failed parallel admission check", cfg.procs)
			}

			// Ensure all procs workers borrow their own main scratch before returning nil for invalid clip,
			// so T5 deterministically proves parallel main execution without flaking to 1 fast worker.
			var mainBorrowed, mainPrepared, clipBorrowed, clipTiled atomic.Int32
			mainBar := newParSyncBarrier(cfg.procs)
			defer mainBar.cancel()
			var barTimedOut atomic.Bool
			testParScratchHook = func(stage parScratchStage, _ *scratch, isClip bool, _ int32) {
				if isClip {
					if stage == parStageAfterGet || stage == parStageAfterPrepare {
						clipBorrowed.Add(1)
					}
					clipTiled.Add(1)
					return
				}
				switch stage {
				case parStageAfterGet:
					mainBorrowed.Add(1)
				case parStageAfterPrepare:
					mainPrepared.Add(1)
				case parStageBeforeTile:
					if !mainBar.await(15*time.Second, nil) {
						barTimedOut.Store(true)
					}
				}
			}
			defer func() { testParScratchHook = nil }()
			nonNilCB := 0
			nPar := tlPar.Draw(reg, func(_ int, _ image.Point, m *image.Alpha) {
				if m != nil {
					nonNilCB++
				}
			})
			testParScratchHook = nil
			mainBar.cancel()
			parBytes := tlPar.Bytes()
			tlPar.Discard()

			if barTimedOut.Load() {
				t.Fatalf("T5 (procs=%d) main barrier timed out", cfg.procs)
			}
			if nPar != wantTouched || nonNilCB != 0 ||
				mainBorrowed.Load() != int32(cfg.procs) || mainPrepared.Load() != int32(cfg.procs) ||
				clipBorrowed.Load() != 0 || clipTiled.Load() != 0 {
				t.Fatalf("T5 invalid clip (procs=%d) failed: n=%d nonNilCB=%d main=(%d,%d) clip=(%d,%d)",
					cfg.procs, nPar, nonNilCB, mainBorrowed.Load(), mainPrepared.Load(), clipBorrowed.Load(), clipTiled.Load())
			}

			// Compare settled contract with serial execution.
			runtime.GOMAXPROCS(1)
			tlSer := NewTilesClipped(sh, reg, cfg.invalidC)
			nSer := tlSer.Draw(reg, func(int, image.Point, *image.Alpha) {})
			serBytes := tlSer.Bytes()
			tlSer.Discard()
			if nSer != nPar || serBytes != parBytes {
				t.Fatalf("T5 contract mismatch vs serial (procs=%d): n=%d/%d bytes=%d/%d",
					cfg.procs, nPar, nSer, parBytes, serBytes)
			}
		}()
	}
}

func TestTilesParallelT6WindowedCleanExactCrossingsZeroGrowth(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(8)
	defer runtime.GOMAXPROCS(prev)

	// 1. Clean union band path (slanted clean diagonals spanning multiple vertical tiles, no interior endpoints).
	cleanShape := &Shape{}
	for k := range 700 {
		x0 := 4.0 + float64(k)*0.07
		cleanShape.add(Pt{x0, 0}, Pt{x0 + 3.0, 0}, Pt{x0 + 4.0, 256}, Pt{x0 + 1.0, 256})
	}
	cleanRect := image.Rect(0, 0, 256, 256)
	runAndAssertNoRealloc := func(name string, sh *Shape, r image.Rectangle, wantMinWorkers int) {
		tl := NewTiles(sh, r)
		defer tl.Discard()
		c0, c1 := int32(0), int32(ceilDiv(r.Dx())-1)
		k0, k1 := 0, ceilDiv(r.Dy())-1
		if !tl.shouldParallelDraw(k0, k1, c0, c1) {
			t.Fatalf("%s unexpectedly failed parallel admission", name)
		}
		var mu sync.Mutex
		tracked := make(map[*scratch][]parFieldRecord)
		workerClaims := make(map[*scratch]int)
		var puts int
		var errs []string
		// Coordinate first wantMinWorkers distinct workers so multi-worker execution cannot flake to 1 worker under host load.
		workerBar := newParSyncBarrier(wantMinWorkers)
		defer workerBar.cancel()

		defer func() { testParScratchHook = nil }()
		testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, _ int32) {
			switch stage {
			case parStageAfterPrepare:
				mu.Lock()
				tracked[sc] = snapshotScratchFields(sc)
				mu.Unlock()
			case parStageBeforeTile:
				mu.Lock()
				workerClaims[sc]++
				isFirstClaim := workerClaims[sc] == 1
				arrivedCount := len(workerClaims)
				mu.Unlock()
				if isFirstClaim && arrivedCount <= wantMinWorkers {
					if !workerBar.await(15*time.Second, nil) {
						mu.Lock()
						errs = append(errs, name+" worker start barrier canceled/timed out")
						mu.Unlock()
					}
				}
			case parStageAfterTile, parStageBeforePut:
				mu.Lock()
				if base, ok := tracked[sc]; ok {
					cur := snapshotScratchFields(sc)
					for i := range base {
						if base[i] != cur[i] {
							errs = append(errs, name+" field mutated: "+base[i].name)
							break
						}
					}
				}
				mu.Unlock()
			case parStageAfterTrim:
				mu.Lock()
				puts++
				mu.Unlock()
			}
		}
		gotPix := make([]byte, r.Dx()*r.Dy())
		n := tl.Draw(r, func(_ int, at image.Point, m *image.Alpha) {
			for y := range m.Rect.Dy() {
				off := (at.Y-r.Min.Y+y)*r.Dx() + (at.X - r.Min.X)
				copy(gotPix[off:off+m.Rect.Dx()], m.Pix[y*m.Stride:y*m.Stride+m.Rect.Dx()])
			}
		})
		testParScratchHook = nil
		workerBar.cancel()
		if len(errs) > 0 {
			t.Fatalf("%s realloc/barrier errors: %v", name, errs)
		}
		if n < 2 || len(tracked) < wantMinWorkers || puts != len(tracked) {
			t.Fatalf("%s failed parallel execution invariant: n=%d workersUsed=%d (< %d) puts=%d",
				name, n, len(tracked), wantMinWorkers, puts)
		}
		if want := Coverage(sh, r); want == nil || !bytes.Equal(gotPix, want.Pix) {
			t.Fatalf("%s pixel output mismatch vs Coverage", name)
		}
	}
	runAndAssertNoRealloc("T6_clean", cleanShape, cleanRect, 4)

	// 2. Windowed + uCrossings + Exact rollback in parallel tiles.
	bowShape := &Shape{}
	bowShape.add(Pt{8.0, 8.0}, Pt{22.0, 8.0}, Pt{22.0, 248.4}, Pt{8.0, 248.4})
	for k := range 4_000 {
		xL := 8.2 + float64(k)*0.002
		xR := 20.2 - float64(k)*0.002
		bowShape.add(Pt{xL, 8.2}, Pt{xR, 8.2}, Pt{xR, 248.2}, Pt{xL, 248.2})
	}
	bowShape.add(Pt{7.8, 128.0}, Pt{56.4, 128.04}, Pt{7.8, 128.04})
	bowShape.add(Pt{24.0, 128.1}, Pt{28.0, 128.3}, Pt{28.0, 128.1}, Pt{24.0, 128.3})
	for k := range 3 {
		y0 := 128.15 + float64(k)*0.2
		x := 30.0 + float64(k)*1.5
		bowShape.add(Pt{x, y0}, Pt{x + 1.0, y0}, Pt{x + 0.5, y0 + 0.1})
	}
	bowShape.add(Pt{40.0, 128.75}, Pt{44.0, 128.75}, Pt{42.0, 128.95})
	bowShape.add(Pt{40.0, 128.75}, Pt{42.0, 128.95}, Pt{44.0, 128.75})
	runAndAssertNoRealloc("T6_windowed_exact", bowShape, image.Rect(0, 0, TileSize, 256), 4)

	// 3. E > maxWinEdges (40,000 edges in a cell) containing an interior winAdmit sub-band: verifies no growth on win* caps.
	bigWinShape := &Shape{}
	for k := range 19_980 {
		xL := 8.2 + float64(k)*0.0004
		xR := 20.2 - float64(k)*0.0004
		bigWinShape.add(Pt{xL, 8.0}, Pt{xR, 8.0}, Pt{xR, 248.0}, Pt{xL, 248.0})
	}
	// Separate X-band [25.8, 48.2] within y=[128, 129) having ~40 edges (< maxWinEdges) bridged into 1 band + >= 8 slabs -> enters winAdmit!
	bigWinShape.add(Pt{25.8, 128.0}, Pt{48.2, 128.04}, Pt{25.8, 128.04})
	for k := range 19 {
		x := 26.2 + float64(k)*1.1
		y0 := 128.08 + float64(k%8)*0.10
		bigWinShape.add(Pt{x, y0}, Pt{x + 0.8, y0}, Pt{x + 0.4, y0 + 0.12})
	}
	runAndAssertNoRealloc("T6_E_over_maxWinEdges", bigWinShape, image.Rect(0, 0, TileSize, 256), 3)
}

func TestTilesParallelT7PanicRecoveryBalanced(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	for _, procs := range []int{2, 8, 64} {
		for _, withClip := range []bool{false, true} {
			func() {
				prev := runtime.GOMAXPROCS(procs)
				defer runtime.GOMAXPROCS(prev)
				sh := makeDenseGridTestShape(700, 4, 4, float64(procs*TileSize-8), 56)
				reg := image.Rect(0, 0, procs*TileSize, TileSize)
				var clips [][]Pt
				if withClip {
					clips = [][]Pt{{{2, 2}, {float64(procs*TileSize - 2), 4}, {float64(procs*TileSize - 4), 60}, {4, 58}}}
				}
				tlSer := NewTilesClipped(sh, reg, clips)
				tlPar := NewTilesClipped(sh, reg, clips)
				panicTile := int32(max(1, procs/2))

				var mu sync.Mutex
				var gets, puts int
				var trimOversized atomic.Bool
				defer func() {
					testParScratchHook = nil
					testTilesWorkerHook = nil
				}()
				testParScratchHook = func(stage parScratchStage, sc *scratch, _ bool, _ int32) {
					mu.Lock()
					defer mu.Unlock()
					switch stage {
					case parStageAfterGet:
						gets++
					case parStageAfterTrim:
						if scratchCapBytes(sc) > TileSize*TileSize+(TileSize+2)*8 {
							trimOversized.Store(true)
						}
						puts++
					}
				}
				testTilesWorkerHook = func(tileIdx int32) {
					if tileIdx == panicTile {
						panic("T7 injected worker panic")
					}
				}

				var parEvents []int
				var recovered any
				func() {
					defer func() { recovered = recover() }()
					tlPar.Draw(reg, func(i int, _ image.Point, _ *image.Alpha) {
						parEvents = append(parEvents, i)
					})
				}()
				testParScratchHook = nil
				testTilesWorkerHook = nil
				tlPar.Discard()

				if recovered == nil {
					tlSer.Discard()
					t.Fatalf("T7 (procs=%d, clip=%v) expected panic", procs, withClip)
				}
				if trimOversized.Load() {
					tlSer.Discard()
					t.Fatalf("T7 (procs=%d, clip=%v) panic trim left > 4,624 B", procs, withClip)
				}
				if gets == 0 || gets != puts {
					tlSer.Discard()
					t.Fatalf("T7 (procs=%d, clip=%v) unbalanced Get/Put: gets=%d puts=%d", procs, withClip, gets, puts)
				}

				runtime.GOMAXPROCS(1)
				testTilesWorkerHook = func(tileIdx int32) {
					if tileIdx == panicTile {
						panic("T7 injected worker panic")
					}
				}
				var serEvents []int
				func() {
					defer func() { _ = recover() }()
					tlSer.Draw(reg, func(i int, _ image.Point, _ *image.Alpha) {
						serEvents = append(serEvents, i)
					})
				}()
				testTilesWorkerHook = nil
				tlSer.Discard()

				if !slices.Equal(parEvents, serEvents) {
					t.Fatalf("T7 (procs=%d, clip=%v) prefix callbacks=%v != serial %v", procs, withClip, parEvents, serEvents)
				}
			}()
		}
	}
}

func TestTilesParallelT8CrossBatchNoStacking(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("parallel workers require non-wasm runtime")
	}
	prev := runtime.GOMAXPROCS(64)
	defer runtime.GOMAXPROCS(prev)

	for _, tileCount := range []int{65, 128, 129} {
		for _, withClip := range []bool{false, true} {
			func() {
				sh := makeDenseGridTestShape(750, 4, 4, float64(tileCount*TileSize-8), 56)
				reg := image.Rect(0, 0, tileCount*TileSize, TileSize)
				var clips [][]Pt
				if withClip {
					clips = [][]Pt{{{2, 2}, {float64(tileCount*TileSize - 2), 4}, {float64(tileCount*TileSize - 4), 60}, {4, 58}}}
				}
				tlPar := NewTilesClipped(sh, reg, clips)

				var mu sync.Mutex
				live := make(map[*scratch]int)
				var totalGets, totalPuts, maxConcurrentBytes, serialOnlyTails int
				var errList []string

				defer func() { testParScratchHook = nil }()
				testParScratchHook = func(stage parScratchStage, sc *scratch, _ bool, _ int32) {
					mu.Lock()
					defer mu.Unlock()
					switch stage {
					case parStageAfterGet:
						totalGets++
					case parStageAfterPrepare:
						live[sc] = scratchCapBytes(sc)
						sum := 0
						for _, b := range live {
							sum += b
						}
						if sum > maxConcurrentBytes {
							maxConcurrentBytes = sum
						}
					case parStageAfterTrim:
						delete(live, sc)
						totalPuts++
					}
				}
				// Also check serial fallback for trailing 1-tile batch on 65 and 129 tiles.
				if tileCount%maxParTileBatch == 1 {
					lastJob := []tileJob{{i: int32(tileCount - 1), k: 0, c: int32(tileCount - 1)}}
					if wLast, _ := tlPar.batchWorkerLimit(lastJob); wLast == 1 {
						serialOnlyTails++
					}
				}

				parPix := make(map[image.Point][]byte, tileCount)
				nPar := tlPar.Draw(reg, func(_ int, at image.Point, m *image.Alpha) {
					mu.Lock()
					if len(live) != 0 {
						errList = append(errList, "T8 workspaces still live during batch publish callback")
					}
					mu.Unlock()
					parPix[at] = slices.Clone(m.Pix)
				})
				testParScratchHook = nil
				tlPar.Discard()

				if len(errList) > 0 {
					t.Fatalf("T8 (tiles=%d clip=%v) hook errors: %v", tileCount, withClip, errList)
				}
				if nPar != tileCount || len(live) != 0 || totalGets == 0 || totalGets != totalPuts || maxConcurrentBytes > maxParWorkspaceBytes {
					t.Fatalf("T8 (tiles=%d clip=%v) failed: n=%d live=%d gets=%d puts=%d maxLive=%d",
						tileCount, withClip, nPar, len(live), totalGets, totalPuts, maxConcurrentBytes)
				}
				if tileCount%maxParTileBatch == 1 && serialOnlyTails != 1 {
					t.Fatalf("T8 trailing 1-tile batch expected serial fallback")
				}

				runtime.GOMAXPROCS(1)
				tlSer := NewTilesClipped(sh, reg, clips)
				nSer := tlSer.Draw(reg, func(_ int, at image.Point, m *image.Alpha) {
					if !bytes.Equal(parPix[at], m.Pix) {
						t.Fatalf("T8 (tiles=%d clip=%v) mismatch vs serial at %v", tileCount, withClip, at)
					}
				})
				tlSer.Discard()
				runtime.GOMAXPROCS(64)
				if nSer != tileCount {
					t.Fatalf("T8 serial expected %d tiles, got %d", tileCount, nSer)
				}
			}()
		}
	}
}

func TestPutScratchPoolCaps(t *testing.T) {
	putScratch(nil) // safe no-op
	prepareParScratch(nil, rowsWorkspacePlan{}, false)
	trimParScratchForPool(nil)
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
