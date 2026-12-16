package paint

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var (
	overlayGuardActive      atomic.Bool
	overlayGrowthViolations atomic.Int64
	overlayHookMu           sync.Mutex
	overlayViolations       []string
	overlayHits             = make(map[string]int64)
	overlayMidHookFn        func(sc *scratch, tag string)
)

func testOverlayCheckAppend(curLen, addLen, curCap int, tag string) {
	if !overlayGuardActive.Load() {
		return
	}
	overlayHookMu.Lock()
	overlayHits[tag]++
	if curLen+addLen > curCap {
		overlayGrowthViolations.Add(1)
		overlayViolations = append(overlayViolations, tag+
			" append overflow len="+strconv.Itoa(curLen)+
			" add="+strconv.Itoa(addLen)+" cap="+strconv.Itoa(curCap))
	}
	overlayHookMu.Unlock()
}

func testOverlayHit(tag string) {
	if !overlayGuardActive.Load() {
		return
	}
	overlayHookMu.Lock()
	overlayHits[tag]++
	overlayHookMu.Unlock()
}

func testOverlayFail(tag string) {
	if !overlayGuardActive.Load() {
		return
	}
	overlayGrowthViolations.Add(1)
	overlayHookMu.Lock()
	overlayViolations = append(overlayViolations, tag)
	overlayHookMu.Unlock()
}

func testOverlayMid(sc *scratch, tag string) {
	if fn := overlayMidHookFn; fn != nil {
		fn(sc, tag)
	}
}

func resetOverlayStats() {
	overlayGrowthViolations.Store(0)
	overlayHookMu.Lock()
	overlayViolations = nil
	clear(overlayHits)
	overlayHookMu.Unlock()
}

func assertOverlayCleanAndHit(t *testing.T, context string, requiredTags []string) {
	t.Helper()
	overlayHookMu.Lock()
	defer overlayHookMu.Unlock()
	if overlayGrowthViolations.Load() > 0 || len(overlayViolations) > 0 {
		t.Fatalf("%s: unexpected slice growth/reallocations (%d): %v",
			context, overlayGrowthViolations.Load(), overlayViolations)
	}
	for _, tag := range requiredTags {
		if overlayHits[tag] == 0 {
			t.Fatalf("%s: expected instrumented site %q to execute (hitCount == 0); hits=%v",
				context, tag, overlayHits)
		}
	}
}

type astSplice struct {
	pos  int
	seq  int
	text string
}

func applySplices(src []byte, splices []astSplice) []byte {
	sort.Slice(splices, func(i, j int) bool {
		if splices[i].pos != splices[j].pos {
			return splices[i].pos > splices[j].pos
		}
		return splices[i].seq > splices[j].seq
	})
	out := make([]byte, len(src))
	copy(out, src)
	for _, sp := range splices {
		tail := out[sp.pos:]
		next := make([]byte, len(out)+len(sp.text))
		copy(next, out[:sp.pos])
		copy(next[sp.pos:], sp.text)
		copy(next[sp.pos+len(sp.text):], tail)
		out = next
	}
	return out
}

func exprText(fset *token.FileSet, src []byte, e ast.Expr) string {
	p0 := fset.Position(e.Pos()).Offset
	p1 := fset.Position(e.End()).Offset
	return string(src[p0:p1])
}

func fieldNameFromCapExpr(e ast.Expr) (string, bool) {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return "", false
	}
	id, ok := call.Fun.(*ast.Ident)
	if !ok || id.Name != "cap" {
		return "", false
	}
	sel, ok := call.Args[0].(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	// Check selector root (sc.uRowDiff, sc.uBuckets, sc.mask.Pix, etc.).
	if root, ok := sel.X.(*ast.Ident); ok && root.Name == "sc" {
		return sel.Sel.Name, true
	}
	if inner, ok := sel.X.(*ast.SelectorExpr); ok {
		if root, ok := inner.X.(*ast.Ident); ok && root.Name == "sc" {
			return inner.Sel.Name + "." + sel.Sel.Name, true
		}
	}
	if idArg, ok := sel.X.(*ast.Ident); ok && idArg.Name == "mask" && sel.Sel.Name == "Pix" {
		return "mask.Pix", true
	}
	return "", false
}

func instrumentUnionHybridSource(srcPath string) ([]byte, []string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcPath, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}

	targetAppends := map[string]map[string]string{
		"rasterUnionGridCell": {
			"localEvs":    "rasterUnionGridCell:uLocalEvs",
			"localEvNext": "rasterUnionGridCell:uLocalEvNext",
			"localEdges":  "rasterUnionGridCell:uLocalEdges",
			"localNext":   "rasterUnionGridCell:uLocalNext",
		},
		"fillUnionSingle": {
			"leftEvents": "fillUnionSingle:uLeftEvents",
			"leftNext":   "fillUnionSingle:uLeftNext",
			"edges":      "fillUnionSingle:uEdges",
			"next":       "fillUnionSingle:uNext",
		},
		"rasterUnionRows": {
			"active":    "rasterUnionRows:uActive",
			"rowEvents": "rasterUnionRows:uRowEvents",
		},
		"rasterUnionLeftOnlyRow": {
			"ys": "rasterUnionLeftOnlyRow:uYs",
		},
		"rasterCleanUnionBand": {
			"slab": "rasterCleanUnionBand:uSlab",
		},
		"integrateCrossings": {
			"events": "integrateCrossings:uCrossings",
		},
		"rasterUnionBandSubSlabs": {
			"ys": "rasterUnionBandSubSlabs:uYs",
		},
		"rasterUnionBandSubSlabsExact": {
			"slab": "rasterUnionBandSubSlabsExact:uSlab",
		},
	}
	targetMakeFuncs := map[string]bool{
		"coverageNonZero":     true,
		"fillUnionSingle":     true,
		"rasterUnionGridCell": true,
		"integrateCrossings":  true,
	}

	var splices []astSplice
	var tags []string
	seq := 0

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		fnName := fn.Name.Name
		wantApp := targetAppends[fnName]
		wantMake := targetMakeFuncs[fnName]
		if wantApp == nil && !wantMake {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			blk, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			for _, stmt := range blk.List {
				// 1. Mid-calculation barrier right before sortFloat64s(ys) in rasterUnionLeftOnlyRow.
				if fnName == "rasterUnionLeftOnlyRow" {
					if es, ok := stmt.(*ast.ExprStmt); ok {
						if call, ok := es.X.(*ast.CallExpr); ok {
							if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "sortFloat64s" {
								seq++
								splices = append(splices, astSplice{
									pos:  fset.Position(stmt.Pos()).Offset,
									seq:  seq,
									text: `testOverlayMid(sc, "LeftOnlyRow")` + "\n\t",
								})
								tags = append(tags, "mid:LeftOnlyRow")
							}
						}
					}
				}
				// 2. Append capacity guards in BlockStmt statements.
				if wantApp != nil {
					if as, ok := stmt.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
						if lhsId, ok := as.Lhs[0].(*ast.Ident); ok {
							if tag, tracked := wantApp[lhsId.Name]; tracked {
								if call, ok := as.Rhs[0].(*ast.CallExpr); ok {
									if fnId, ok := call.Fun.(*ast.Ident); ok && fnId.Name == "append" && len(call.Args) >= 2 {
										arg0 := exprText(fset, src, call.Args[0])
										addN := len(call.Args) - 1
										fullTag := tag
										if addN > 1 {
											fullTag += "_init" + strconv.Itoa(addN)
										}
										seq++
										splices = append(splices, astSplice{
											pos: fset.Position(stmt.Pos()).Offset,
											seq: seq,
											text: "testOverlayCheckAppend(len(" + arg0 + "), " +
												strconv.Itoa(addN) + ", cap(" + arg0 + "), " +
												strconv.Quote(fullTag) + ")\n\t",
										})
										tags = append(tags, fullTag)
									}
								}
							}
						}
					}
				}
				// 3. Reallocation `if cap(...) < ... { ... = make(...) }` guards.
				if wantMake {
					if ifs, ok := stmt.(*ast.IfStmt); ok && ifs.Body != nil {
						if bin, ok := ifs.Cond.(*ast.BinaryExpr); ok && bin.Op == token.LSS {
							if fieldName, isCap := fieldNameFromCapExpr(bin.X); isCap {
								tag := "make:" + fnName + ":" + fieldName
								seq++
								splices = append(splices, astSplice{
									pos:  fset.Position(ifs.Body.Lbrace).Offset + 1,
									seq:  seq,
									text: "\n\t\ttestOverlayFail(" + strconv.Quote(tag) + ")",
								})
								tags = append(tags, tag)
							}
						}
					}
				}
			}
			return true
		})
	}
	return applySplices(src, splices), tags, nil
}

func instrumentUnionWindowedSource(srcPath string) ([]byte, []string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, nil, err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, srcPath, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}

	targetAppends := map[string]map[string]string{
		"rasterUnionBandWindowed": {
			"winActive": "rasterUnionBandWindowed:wWinActive",
			"candEdges": "rasterUnionBandWindowed:wCandEdges",
			"slab":      "rasterUnionBandWindowed:uSlab",
		},
	}

	var splices []astSplice
	var tags []string
	seq := 0

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		fnName := fn.Name.Name
		if fnName == "growSlice" {
			seq++
			splices = append(splices, astSplice{
				pos:  fset.Position(fn.Body.Lbrace).Offset + 1,
				seq:  seq,
				text: "\n\ttestOverlayHit(\"growSlice\")",
			})
			tags = append(tags, "hit:growSlice")
			for _, stmt := range fn.Body.List {
				if ifs, ok := stmt.(*ast.IfStmt); ok && ifs.Body != nil {
					seq++
					splices = append(splices, astSplice{
						pos:  fset.Position(ifs.Body.Lbrace).Offset + 1,
						seq:  seq,
						text: "\n\t\ttestOverlayFail(\"growSlice:realloc\")",
					})
					tags = append(tags, "growSlice:realloc")
				}
			}
			continue
		}
		wantApp := targetAppends[fnName]
		if wantApp == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			blk, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			for _, stmt := range blk.List {
				if as, ok := stmt.(*ast.AssignStmt); ok && len(as.Lhs) == 1 && len(as.Rhs) == 1 {
					if lhsId, ok := as.Lhs[0].(*ast.Ident); ok {
						if tag, tracked := wantApp[lhsId.Name]; tracked {
							if call, ok := as.Rhs[0].(*ast.CallExpr); ok {
								if fnId, ok := call.Fun.(*ast.Ident); ok && fnId.Name == "append" && len(call.Args) >= 2 {
									arg0 := exprText(fset, src, call.Args[0])
									addN := len(call.Args) - 1
									seq++
									splices = append(splices, astSplice{
										pos: fset.Position(stmt.Pos()).Offset,
										seq: seq,
										text: "testOverlayCheckAppend(len(" + arg0 + "), " +
											strconv.Itoa(addN) + ", cap(" + arg0 + "), " +
											strconv.Quote(tag) + ")\n\t",
									})
									tags = append(tags, tag)
								}
							}
						}
					}
				}
			}
			return true
		})
	}
	return applySplices(src, splices), tags, nil
}

func TestTilesParallelOverlayZeroGrowthAndMidBarriers(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("overlay subprocess verification requires non-wasm runtime")
	}
	if os.Getenv("AMBI_PAINT_OVERLAY_ACTIVE") == "1" {
		return
	}

	pkgDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	hybridPath := filepath.Join(pkgDir, "union_hybrid.go")
	winPath := filepath.Join(pkgDir, "union_windowed.go")

	hybridOut, hybridTags, err := instrumentUnionHybridSource(hybridPath)
	if err != nil {
		t.Fatalf("instrument union_hybrid.go: %v", err)
	}
	winOut, winTags, err := instrumentUnionWindowedSource(winPath)
	if err != nil {
		t.Fatalf("instrument union_windowed.go: %v", err)
	}

	// Ensure AST instrumentation matched all expected slice sites and mid barriers.
	allTags := make(map[string]int)
	for _, tg := range append(hybridTags, winTags...) {
		allTags[tg]++
	}
	requiredInstrumentation := []string{
		"mid:LeftOnlyRow",
		"rasterUnionGridCell:uLocalEvs",
		"rasterUnionGridCell:uLocalEvNext",
		"rasterUnionGridCell:uLocalEdges",
		"rasterUnionGridCell:uLocalNext",
		"fillUnionSingle:uLeftEvents",
		"fillUnionSingle:uLeftNext",
		"fillUnionSingle:uEdges",
		"fillUnionSingle:uNext",
		"rasterUnionRows:uActive",
		"rasterUnionRows:uRowEvents",
		"rasterUnionLeftOnlyRow:uYs_init2",
		"rasterUnionLeftOnlyRow:uYs",
		"rasterCleanUnionBand:uSlab",
		"integrateCrossings:uCrossings",
		"rasterUnionBandSubSlabs:uYs_init2",
		"rasterUnionBandSubSlabs:uYs",
		"rasterUnionBandSubSlabsExact:uSlab",
		"hit:growSlice",
		"growSlice:realloc",
		"rasterUnionBandWindowed:wWinActive",
		"rasterUnionBandWindowed:wCandEdges",
		"rasterUnionBandWindowed:uSlab",
		"make:coverageNonZero:mask.Pix",
		"make:fillUnionSingle:uRowDiff",
		"make:fillUnionSingle:uBuckets",
		"make:fillUnionSingle:uLeftBuckets",
		"make:rasterUnionGridCell:uRowDiff",
		"make:integrateCrossings:uMinBot",
	}
	for _, req := range requiredInstrumentation {
		if allTags[req] == 0 {
			t.Fatalf("AST instrumenter missed required site %q; got=%v", req, allTags)
		}
	}

	tmpDir := t.TempDir()
	hybridDst := filepath.Join(tmpDir, "union_hybrid.go")
	winDst := filepath.Join(tmpDir, "union_windowed.go")
	if err := os.WriteFile(hybridDst, hybridOut, 0o600); err != nil {
		t.Fatalf("write instrumented hybrid: %v", err)
	}
	if err := os.WriteFile(winDst, winOut, 0o600); err != nil {
		t.Fatalf("write instrumented windowed: %v", err)
	}

	overlayDoc := struct {
		Replace map[string]string
	}{
		Replace: map[string]string{
			hybridPath: hybridDst,
			winPath:    winDst,
		},
	}
	overlayBytes, err := json.Marshal(overlayDoc)
	if err != nil {
		t.Fatalf("marshal overlay json: %v", err)
	}
	overlayFile := filepath.Join(tmpDir, "overlay.json")
	if err := os.WriteFile(overlayFile, overlayBytes, 0o600); err != nil {
		t.Fatalf("write overlay json: %v", err)
	}

	args := []string{"test", "-overlay=" + overlayFile, "-count=1"}
	if paintRaceDetector() {
		args = append(args, "-race")
	}
	args = append(args, "-v", "-run", "^TestTilesParallelOverlayActiveSuite$", ".")
	cmd := exec.Command("go", args...)
	cmd.Dir = pkgDir
	cmd.Env = append(os.Environ(), "AMBI_PAINT_OVERLAY_ACTIVE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("overlay verification failed: %v\n%s", err, string(out))
	}
	t.Logf("overlay active suite output:\n%s", string(out))
}

func TestTilesParallelOverlayActiveSuite(t *testing.T) {
	if os.Getenv("AMBI_PAINT_OVERLAY_ACTIVE") != "1" {
		t.Skip("runs only inside instrumented -overlay test subprocess")
	}

	// 1. Overlay-T1: 64-way clipped synchronous clipMid barrier inside rasterUnionLeftOnlyRow (128 live scratches <= 32 MiB, 0 growth).
	func() {
		prev := runtime.GOMAXPROCS(64)
		defer runtime.GOMAXPROCS(prev)
		defer func() {
			testParScratchHook = nil
			overlayMidHookFn = nil
			overlayGuardActive.Store(false)
		}()

		sh, clips, region, drawRect := makeT1ShapeAndClip()
		tl := NewTilesClipped(sh, region, clips)
		defer tl.Discard()

		plan := planParallelWorkspace(0, 11_670, 4)
		var mu sync.Mutex
		type wsRole struct {
			isClip bool
			base   []parFieldRecord
		}
		live := make(map[*scratch]wsRole, 128)
		var mainMidHits, clipMidHits, liveMainAtBar, liveClipAtBar, distinctAtBar, observedAtBar int
		var errs []string
		var barCount atomic.Int32
		barReady := make(chan struct{})

		testParScratchHook = func(stage parScratchStage, sc *scratch, isClip bool, _ int32) {
			mu.Lock()
			defer mu.Unlock()
			switch stage {
			case parStageAfterPrepare:
				live[sc] = wsRole{isClip: isClip, base: snapshotScratchFields(sc)}
			case parStageAfterTrim:
				delete(live, sc)
			}
		}
		overlayMidHookFn = func(sc *scratch, _ string) {
			mu.Lock()
			role, ok := live[sc]
			if !ok {
				errs = append(errs, "overlay T1 mid hit with untracked scratch")
				mu.Unlock()
				return
			}
			cur := snapshotScratchFields(sc)
			for i := range role.base {
				if role.base[i] != cur[i] {
					errs = append(errs, "overlay T1 mid base moved: "+role.base[i].name)
					break
				}
			}
			if !role.isClip {
				mainMidHits++
				mu.Unlock()
				return
			}
			clipMidHits++
			mu.Unlock()

			if n := barCount.Add(1); n == 64 {
				mu.Lock()
				sum, lm, lc := 0, 0, 0
				for s, r := range live {
					sum += scratchCapBytes(s)
					if r.isClip {
						lc++
					} else {
						lm++
					}
				}
				liveMainAtBar = lm
				liveClipAtBar = lc
				distinctAtBar = len(live)
				observedAtBar = sum
				mu.Unlock()
				close(barReady)
			} else {
				select {
				case <-barReady:
				case <-time.After(15 * time.Second):
					mu.Lock()
					errs = append(errs, "overlay T1 clipMid barrier timed out")
					mu.Unlock()
				}
			}
		}

		resetOverlayStats()
		overlayGuardActive.Store(true)
		nPar := tl.Draw(drawRect, func(int, image.Point, *image.Alpha) {})
		overlayGuardActive.Store(false)
		overlayMidHookFn = nil
		testParScratchHook = nil

		if len(errs) > 0 {
			t.Fatalf("overlay T1 errors: %v", errs)
		}
		assertOverlayCleanAndHit(t, "Overlay-T1", []string{
			"rasterUnionRows:uRowEvents",
			"rasterUnionLeftOnlyRow:uYs_init2",
			"rasterUnionLeftOnlyRow:uYs",
			"fillUnionSingle:uLeftEvents",
			"fillUnionSingle:uLeftNext",
		})
		if nPar != 64 || mainMidHits != 64 || clipMidHits != 64 ||
			liveMainAtBar != 64 || liveClipAtBar != 64 || distinctAtBar != 128 ||
			observedAtBar != 64*plan.totalBytes() || observedAtBar > maxParWorkspaceBytes {
			t.Fatalf("overlay T1 barrier check failed: n=%d mid=(%d,%d) live=(%d,%d) distinct=%d obs=%d want=%d",
				nPar, mainMidHits, clipMidHits, liveMainAtBar, liveClipAtBar, distinctAtBar, observedAtBar, 64*plan.totalBytes())
		}
		t.Logf("Overlay-T1 clipMid barrier: distinct=%d observed=%d (<= %d), 0 growth",
			distinctAtBar, observedAtBar, maxParWorkspaceBytes)
	}()

	// 2. Overlay-T2: 32-way x 64-tile dual-round barrier holding inside 2nd-tile rasterUnionLeftOnlyRow (mainMid).
	func() {
		prev := runtime.GOMAXPROCS(32)
		defer runtime.GOMAXPROCS(prev)
		defer func() {
			testParScratchHook = nil
			overlayMidHookFn = nil
			overlayGuardActive.Store(false)
		}()

		sh, region, drawRect := makeT2Shape()
		tl := NewTiles(sh, region)
		defer tl.Discard()
		plan := planRowsWorkspace(0, 14_337, false)

		type wsRec struct {
			claims int
			base   []parFieldRecord
		}
		var mu sync.Mutex
		tracked := make(map[*scratch]*wsRec, 32)
		var r1Count, r2MidCount atomic.Int32
		r1Ready := make(chan struct{})
		r2Ready := make(chan struct{})
		var observedAtBar, distinctAtBar int
		var errs []string

		testParScratchHook = func(stage parScratchStage, sc *scratch, _ bool, _ int32) {
			switch stage {
			case parStageAfterPrepare:
				mu.Lock()
				tracked[sc] = &wsRec{base: snapshotScratchFields(sc)}
				mu.Unlock()
			case parStageBeforeTile:
				mu.Lock()
				wr := tracked[sc]
				wr.claims++
				c := wr.claims
				mu.Unlock()
				if c == 1 {
					if r1Count.Add(1) == 32 {
						close(r1Ready)
					} else {
						select {
						case <-r1Ready:
						case <-time.After(15 * time.Second):
							mu.Lock()
							errs = append(errs, "overlay T2 r1 timed out")
							mu.Unlock()
						}
					}
				} else if c > 2 {
					mu.Lock()
					errs = append(errs, "overlay T2 worker took > 2 tiles")
					mu.Unlock()
				}
			}
		}
		overlayMidHookFn = func(sc *scratch, _ string) {
			mu.Lock()
			wr := tracked[sc]
			c := wr.claims
			mu.Unlock()
			if c != 2 {
				return
			}
			if r2MidCount.Add(1) == 32 {
				mu.Lock()
				sum := 0
				for s, r := range tracked {
					if r.claims != 2 || cap(s.uLocalEvs) != 14337 || cap(s.uLocalEvNext) != 14337 ||
						cap(s.uRowEvents) != 14337 || cap(s.uYs) != 14339 {
						errs = append(errs, "overlay T2 unexpected caps on 2nd tile mid")
						break
					}
					cur := snapshotScratchFields(s)
					for k := range r.base {
						if r.base[k] != cur[k] {
							errs = append(errs, "overlay T2 addr changed at mainMid: "+r.base[k].name)
							break
						}
					}
					sum += scratchCapBytes(s)
				}
				distinctAtBar = len(tracked)
				observedAtBar = sum
				mu.Unlock()
				close(r2Ready)
			} else {
				select {
				case <-r2Ready:
				case <-time.After(15 * time.Second):
					mu.Lock()
					errs = append(errs, "overlay T2 mainMid barrier timed out")
					mu.Unlock()
				}
			}
		}

		resetOverlayStats()
		overlayGuardActive.Store(true)
		nPar := tl.Draw(drawRect, func(int, image.Point, *image.Alpha) {})
		overlayGuardActive.Store(false)
		overlayMidHookFn = nil
		testParScratchHook = nil

		if len(errs) > 0 {
			t.Fatalf("overlay T2 errors: %v", errs)
		}
		assertOverlayCleanAndHit(t, "Overlay-T2", []string{
			"rasterUnionGridCell:uLocalEvs",
			"rasterUnionGridCell:uLocalEvNext",
			"rasterUnionRows:uRowEvents",
			"rasterUnionLeftOnlyRow:uYs_init2",
			"rasterUnionLeftOnlyRow:uYs",
		})
		if nPar != 64 || distinctAtBar != 32 || observedAtBar != 32*plan.bytes || observedAtBar > maxParWorkspaceBytes {
			t.Fatalf("overlay T2 failed: n=%d distinct=%d obs=%d want=%d",
				nPar, distinctAtBar, observedAtBar, 32*plan.bytes)
		}
		t.Logf("Overlay-T2 mainMid barrier: distinct=%d observed=%d (<= %d), 0 growth",
			distinctAtBar, observedAtBar, maxParWorkspaceBytes)
	}()

	// 3. Overlay-T3: Multi-polygon clip reuse (4, 240, 4, 240) covering clip uEdges/uNext/uYs zero-growth.
	func() {
		prev := runtime.GOMAXPROCS(32)
		defer runtime.GOMAXPROCS(prev)
		defer overlayGuardActive.Store(false)

		sh := &Shape{}
		for range 1200 {
			sh.add(Pt{8, 8}, Pt{2168, 8}, Pt{2168, 128}, Pt{8, 128})
		}
		reg := image.Rect(0, 0, 2176, 128)
		drawRect := image.Rect(64, 0, 2112, 128)
		clips := [][]Pt{
			{{32, 4}, {2144, 4}, {2144, 124}, {32, 124}},
			makePolyClip(1088, 64, 1080, 62, 240),
			{{48, 8}, {2128, 8}, {2128, 120}, {48, 120}},
			makePolyClip(1088, 64, 1070, 58, 240),
		}
		tl := NewTilesClipped(sh, reg, clips)
		defer tl.Discard()

		resetOverlayStats()
		overlayGuardActive.Store(true)
		nPar := tl.Draw(drawRect, func(int, image.Point, *image.Alpha) {})
		overlayGuardActive.Store(false)
		if nPar != 64 {
			t.Fatalf("overlay T3 expected 64 tiles, got %d", nPar)
		}
		assertOverlayCleanAndHit(t, "Overlay-T3", []string{
			"fillUnionSingle:uEdges",
			"fillUnionSingle:uNext",
			"fillUnionSingle:uLeftEvents",
			"fillUnionSingle:uLeftNext",
			"rasterUnionRows:uActive",
			"rasterUnionBandSubSlabs:uYs_init2",
			"rasterUnionBandSubSlabs:uYs",
		})
	}()

	// 4. Overlay-T6: Clean + Windowed + Crossings + Exact rollback zero-growth with mandatory path coverage.
	func() {
		prev := runtime.GOMAXPROCS(8)
		defer runtime.GOMAXPROCS(prev)
		defer overlayGuardActive.Store(false)

		cleanShape := &Shape{}
		for k := range 700 {
			x0 := 4.0 + float64(k)*0.07
			cleanShape.add(Pt{x0, 0}, Pt{x0 + 3.0, 0}, Pt{x0 + 4.0, 256}, Pt{x0 + 1.0, 256})
		}
		cleanRect := image.Rect(0, 0, 256, 256)
		tlClean := NewTiles(cleanShape, cleanRect)
		defer tlClean.Discard()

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
		bowRect := image.Rect(0, 0, TileSize, 256)
		tlBow := NewTiles(bowShape, bowRect)
		defer tlBow.Discard()

		resetOverlayStats()
		overlayGuardActive.Store(true)
		nClean := tlClean.Draw(cleanRect, func(int, image.Point, *image.Alpha) {})
		nBow := tlBow.Draw(bowRect, func(int, image.Point, *image.Alpha) {})
		overlayGuardActive.Store(false)

		if nClean < 2 || nBow != 4 {
			t.Fatalf("overlay T6 tile counts unexpected: nClean=%d nBow=%d", nClean, nBow)
		}
		assertOverlayCleanAndHit(t, "Overlay-T6", []string{
			"rasterUnionGridCell:uLocalEdges",
			"rasterUnionGridCell:uLocalNext",
			"rasterUnionRows:uActive",
			"rasterCleanUnionBand:uSlab",
			"growSlice",
			"rasterUnionBandWindowed:wWinActive",
			"rasterUnionBandWindowed:wCandEdges",
			"rasterUnionBandWindowed:uSlab",
			"rasterUnionBandSubSlabs:uYs_init2",
			"rasterUnionBandSubSlabs:uYs",
			"integrateCrossings:uCrossings",
			"rasterUnionBandSubSlabsExact:uSlab",
		})

		// Also verify E > maxWinEdges (40,000 edges per cell) entering winAdmit triggers zero growth across all w*/u* slices.
		bigWinShape := &Shape{}
		for k := range 19_980 {
			xL := 8.2 + float64(k)*0.0004
			xR := 20.2 - float64(k)*0.0004
			bigWinShape.add(Pt{xL, 8.0}, Pt{xR, 8.0}, Pt{xR, 248.0}, Pt{xL, 248.0})
		}
		bigWinShape.add(Pt{25.8, 128.0}, Pt{48.2, 128.04}, Pt{25.8, 128.04})
		for k := range 19 {
			x := 26.2 + float64(k)*1.1
			y0 := 128.08 + float64(k%8)*0.10
			bigWinShape.add(Pt{x, y0}, Pt{x + 0.8, y0}, Pt{x + 0.4, y0 + 0.12})
		}
		tlBigWin := NewTiles(bigWinShape, bowRect)
		defer tlBigWin.Discard()
		resetOverlayStats()
		overlayGuardActive.Store(true)
		nBigWin := tlBigWin.Draw(bowRect, func(int, image.Point, *image.Alpha) {})
		overlayGuardActive.Store(false)
		if nBigWin < 2 {
			t.Fatalf("overlay T6 E>maxWinEdges expected >= 2 tiles, got %d", nBigWin)
		}
		assertOverlayCleanAndHit(t, "Overlay-T6-E>maxWinEdges", []string{
			"rasterUnionGridCell:uLocalEdges",
			"rasterUnionBandWindowed:wWinActive",
			"rasterUnionBandWindowed:wCandEdges",
			"growSlice",
		})
	}()
}
