package layout

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// layoutParentSizeReads lists every reviewed reader/consumer of
// layoutInput.parentSize and cachedInput.parentSize across non-test files in
// internal/layout (ADR-097 §4.4, §6). Adding a new read without registering it
// (or changing its count) fails TestLayoutParentSizeReadGuard so L3a's
// normalization audit stays complete.
var layoutParentSizeReads = map[string]struct {
	count  int
	reason string
}{
	"cache.go:cacheKeyFrom:layoutInput.parentSize":                        {1, "Derives the exact cache key from the node's parentSize input."},
	"cache.go:packInput:layoutInput.parentSize":                           {1, "Snapshots parentSize into cachedInput for revalidation."},
	"cache.go:(*cachedInput).key:cachedInput.parentSize":                  {1, "Rebuilds the cache key from the snapshotted parentSize."},
	"cache.go:(*cachedInput).unpack:cachedInput.parentSize":               {1, "Restores parentSize when revalidating a cached question."},
	"cache.go:makeCacheKey:param(parentSize)":                             {2, "Encodes parentSize.Width and parentSize.Height into cacheKey."},
	"compute.go:refineSelfFeedForward:layoutInput.parentSize":             {3, "Resolves min, max and preferred size percentages for feed-forward constraint refinement."},
	"compute.go:resolveKnownSizePair:param(parentSize)":                   {2, "Resolves known width and height percentages for feed-forward constraint refinement."},
	"compute.go:(*Tree).recordObservedConstraints:layoutInput.parentSize": {2, "Resolves padding and quantized border percentages once for self and inner feed-forward constraints."},
	"flexbox.go:(*Tree).computeFlexboxLayout:local(parentSize)":           {5, "Resolves padding, border, min, max and size percentages against parentSize."},
	"flexbox.go:(*Tree).computePreliminary:layoutInput.parentSize":        {1, "Passes inputs.parentSize into computeConstants."},
	"flexbox.go:(*Tree).computeConstants:param(parentSize)":               {4, "Resolves padding, border, min and max percentages against parentSize."},
	"grid.go:computeGridContainerConstants:layoutInput.parentSize":        {5, "Resolves padding, border, min, max and preferred size percentages against parentSize."},
	"leaf.go:(*Tree).computeLeafLayout:local(parentSize)":                 {5, "Resolves padding, border, size, min and max percentages against parentSize."},
	"math.go:resolveSize:param(ctx)":                                      {2, "Resolves percentage Width and Height dimensions against parentSize."},
	"tree.go:(*Tree).computeChildLayout:local(rawParentSize)":             {2, "Snapshots unnormalized parentSize for ambi_layoutcheck differential verification after L3a normalization."},
}

func TestLayoutParentSizeReadGuard(t *testing.T) {
	fs, files, info, pkg := typeCheckLayoutPackage(t)
	seen, unaudited := collectParentSizeReads(t, fs, files, info, pkg)
	for _, u := range unaudited {
		if _, ok := layoutParentSizeReads[u.key]; !ok {
			t.Errorf("%s: %s reads %s without an audited entry in layoutParentSizeReads (ADR-097)", u.pos, u.fnName, u.target)
		}
	}

	keys := make([]string, 0, len(layoutParentSizeReads))
	for k := range layoutParentSizeReads {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		want := layoutParentSizeReads[key]
		if want.reason == "" || seen[key] != want.count {
			t.Errorf("audited parentSize read %s: reason=%q, %d reads, want %d; update layoutParentSizeReads", key, want.reason, seen[key], want.count)
		}
	}
}

func TestLayoutParentSizeReadGuardRejectsCompoundAssign(t *testing.T) {
	const extraName = "compound_assign_probe.go"
	const extraSrc = `package layout

func probeCompoundAssign(in layoutInput) {
	in.parentSize.Width += 0
}

func probeAliasCompoundAssign(in layoutInput) {
	ps := in.parentSize
	ps.Width += 0
}
`
	fs, files, info, pkg := typeCheckLayoutPackageWithExtra(t, extraName, extraSrc)
	seen, _ := collectParentSizeReads(t, fs, files, info, pkg)

	wantKeys := []string{
		extraName + ":probeCompoundAssign:layoutInput.parentSize",
		extraName + ":probeAliasCompoundAssign:local(ps)",
	}
	for _, key := range wantKeys {
		if seen[key] != 1 {
			t.Errorf("compound assignment read %s count = %d, want 1", key, seen[key])
		}
		if _, ok := layoutParentSizeReads[key]; ok {
			t.Fatalf("unexpected audited entry for %s", key)
		}
	}
}

func TestLayoutParentSizeReadGuardRejectsComplexLHSAndMapKeys(t *testing.T) {
	const extraName = "guard_bypass_probe.go"
	const extraSrc = `package layout

func probeMapIndexAssign(m map[optF64]bool, in layoutInput) {
	m[in.parentSize.Width] = true
}

func probeSliceFieldAssign(s []Point[float32], in layoutInput) {
	s[int(in.parentSize.Width)].X = 0
}

func probeDerefCallAssign(ptr func(optF64) *float32, in layoutInput) {
	*ptr(in.parentSize.Width) = 0
}

func probeMapLiteralKey(in layoutInput) map[optF64]bool {
	return map[optF64]bool{in.parentSize.Width: true}
}

func probeSliceLiteralElem(in layoutInput) []optF64 {
	return []optF64{in.parentSize.Width}
}
`
	fs, files, info, pkg := typeCheckLayoutPackageWithExtra(t, extraName, extraSrc)
	seen, _ := collectParentSizeReads(t, fs, files, info, pkg)

	wantKeys := []string{
		extraName + ":probeMapIndexAssign:layoutInput.parentSize",
		extraName + ":probeSliceFieldAssign:layoutInput.parentSize",
		extraName + ":probeDerefCallAssign:layoutInput.parentSize",
		extraName + ":probeMapLiteralKey:layoutInput.parentSize",
		extraName + ":probeSliceLiteralElem:layoutInput.parentSize",
	}
	for _, key := range wantKeys {
		if seen[key] != 1 {
			t.Errorf("guard bypass probe %s count = %d, want 1", key, seen[key])
		}
		if _, ok := layoutParentSizeReads[key]; ok {
			t.Fatalf("unexpected audited entry for %s", key)
		}
	}
}

func TestLayoutParentSizeReadGuardRejectsNestedReceivers(t *testing.T) {
	const extraName = "guard_nested_probe.go"
	const extraSrc = `package layout

func probeAliasNestedReceiver(candidates map[bool]layoutInput, inputs layoutInput) optF64 {
	parentSize := candidates[inputs.parentSize.Width.isSome()].parentSize
	return parentSize.Width
}

func probeParenAliasNestedReceiver(candidates map[bool]layoutInput, inputs layoutInput) optF64 {
	parentSize := (candidates[inputs.parentSize.Width.isSome()].parentSize)
	return parentSize.Width
}

func probeSelectorNestedReceiver(candidates map[bool]layoutInput, inputs layoutInput) optF64 {
	return candidates[inputs.parentSize.Width.isSome()].parentSize.Width
}
`
	fs, files, info, pkg := typeCheckLayoutPackageWithExtra(t, extraName, extraSrc)
	seen, _ := collectParentSizeReads(t, fs, files, info, pkg)

	wantCounts := map[string]int{
		extraName + ":probeAliasNestedReceiver:layoutInput.parentSize":      1,
		extraName + ":probeAliasNestedReceiver:local(parentSize)":           1,
		extraName + ":probeParenAliasNestedReceiver:layoutInput.parentSize": 1,
		extraName + ":probeParenAliasNestedReceiver:local(parentSize)":      1,
		extraName + ":probeSelectorNestedReceiver:layoutInput.parentSize":   2,
	}
	for key, want := range wantCounts {
		if seen[key] != want {
			t.Errorf("nested receiver probe %s count = %d, want %d", key, seen[key], want)
		}
		if _, ok := layoutParentSizeReads[key]; ok {
			t.Fatalf("unexpected audited entry for %s", key)
		}
	}
}

type parentSizeRead struct {
	key    string
	pos    token.Position
	fnName string
	target string
}

func collectParentSizeReads(t *testing.T, fs *token.FileSet, files []*ast.File, info *types.Info, pkg *types.Package) (map[string]int, []parentSizeRead) {
	t.Helper()
	layoutInputStruct := pkg.Scope().Lookup("layoutInput").Type().Underlying().(*types.Struct)
	cachedInputStruct := pkg.Scope().Lookup("cachedInput").Type().Underlying().(*types.Struct)
	trackedFields := map[types.Object]string{}
	addField := func(typName string, st *types.Struct, fieldName string) {
		for i := range st.NumFields() {
			if f := st.Field(i); f.Name() == fieldName {
				trackedFields[f] = typName + "." + fieldName
				return
			}
		}
		t.Fatalf("%s has no field %s", typName, fieldName)
	}
	addField("layoutInput", layoutInputStruct, "parentSize")
	addField("cachedInput", cachedInputStruct, "parentSize")

	// Track local bindings (e.g. parentSize := inputs.parentSize) and
	// package-internal function parameters receiving parentSize so indirect
	// reads in helpers like computeConstants and makeCacheKey are audited too.
	trackedVars := map[types.Object]string{}
	var funcs []*ast.FuncDecl
	for _, f := range files {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				funcs = append(funcs, fn)
			}
		}
	}

	// Fixed-point discovery of local aliases and parameter propagation.
	unwrapParens := func(e ast.Expr) ast.Expr {
		for {
			p, ok := e.(*ast.ParenExpr)
			if !ok {
				return e
			}
			e = p.X
		}
	}
	isTrackedExpr := func(e ast.Expr) bool {
		switch x := unwrapParens(e).(type) {
		case *ast.SelectorExpr:
			if sel := info.Selections[x]; sel != nil && trackedFields[sel.Obj()] != "" {
				return true
			}
		case *ast.Ident:
			if obj := info.Uses[x]; obj != nil && trackedVars[obj] != "" {
				return true
			}
		}
		return false
	}

	funcObjs := map[*types.Func]*ast.FuncDecl{}
	for _, fn := range funcs {
		if obj, ok := info.Defs[fn.Name].(*types.Func); ok {
			funcObjs[obj] = fn
		}
	}

	for changed := true; changed; {
		changed = false
		for _, fn := range funcs {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					if (n.Tok == token.ASSIGN || n.Tok == token.DEFINE) && len(n.Lhs) == len(n.Rhs) {
						for i, rhs := range n.Rhs {
							if !isTrackedExpr(rhs) {
								continue
							}
							if id, ok := n.Lhs[i].(*ast.Ident); ok {
								obj := info.Defs[id]
								if obj == nil {
									obj = info.Uses[id]
								}
								if obj != nil && trackedVars[obj] == "" {
									trackedVars[obj] = "local(" + id.Name + ")"
									changed = true
								}
							}
						}
					}
				case *ast.CallExpr:
					var callee *types.Func
					switch fun := n.Fun.(type) {
					case *ast.Ident:
						callee, _ = info.Uses[fun].(*types.Func)
					case *ast.SelectorExpr:
						if sel := info.Selections[fun]; sel != nil {
							callee, _ = sel.Obj().(*types.Func)
						} else {
							callee, _ = info.Uses[fun.Sel].(*types.Func)
						}
					}
					if callee == nil {
						return true
					}
					decl := funcObjs[callee]
					if decl == nil || decl.Type.Params == nil {
						return true
					}
					var paramObjs []*types.Var
					for _, field := range decl.Type.Params.List {
						for _, pName := range field.Names {
							if obj, ok := info.Defs[pName].(*types.Var); ok {
								paramObjs = append(paramObjs, obj)
							}
						}
					}
					for i, arg := range n.Args {
						if i < len(paramObjs) && isTrackedExpr(arg) {
							pObj := paramObjs[i]
							if trackedVars[pObj] == "" {
								trackedVars[pObj] = "param(" + pObj.Name() + ")"
								changed = true
							}
						}
					}
				}
				return true
			})
		}
	}

	// Skip only pure write/alias AST nodes themselves (never pruning subtrees).
	skipSelf := map[ast.Node]bool{}
	var markAssignWriteTarget func(ast.Expr)
	markAssignWriteTarget = func(expr ast.Expr) {
		switch e := expr.(type) {
		case *ast.Ident:
			skipSelf[e] = true
		case *ast.SelectorExpr:
			skipSelf[e] = true
			markAssignWriteTarget(e.X)
		}
	}
	for _, fn := range funcs {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				if n.Tok != token.ASSIGN && n.Tok != token.DEFINE {
					return true
				}
				for i, l := range n.Lhs {
					markAssignWriteTarget(l)
					if i < len(n.Rhs) {
						if lid, ok := l.(*ast.Ident); ok {
							obj := info.Defs[lid]
							if obj == nil {
								obj = info.Uses[lid]
							}
							if obj != nil && trackedVars[obj] != "" && isTrackedExpr(n.Rhs[i]) {
								skipSelf[unwrapParens(n.Rhs[i])] = true
							}
						}
					}
				}
			case *ast.CompositeLit:
				if tv, ok := info.Types[n]; ok && tv.Type != nil {
					if _, isStruct := tv.Type.Underlying().(*types.Struct); isStruct {
						for _, el := range n.Elts {
							if kv, ok := el.(*ast.KeyValueExpr); ok {
								skipSelf[kv.Key] = true
							}
						}
					}
				}
			}
			return true
		})
	}

	funcDisplayName := func(fn *ast.FuncDecl) string {
		if fn.Recv == nil || len(fn.Recv.List) == 0 {
			return fn.Name.Name
		}
		typ := types.ExprString(fn.Recv.List[0].Type)
		return "(" + typ + ")." + fn.Name.Name
	}

	seen := map[string]int{}
	var reads []parentSizeRead
	for _, f := range files {
		file := filepath.Base(fs.Position(f.Pos()).Filename)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnName := funcDisplayName(fn)
			record := func(pos token.Pos, target string) {
				key := file + ":" + fnName + ":" + target
				seen[key]++
				reads = append(reads, parentSizeRead{
					key:    key,
					pos:    fs.Position(pos),
					fnName: fnName,
					target: target,
				})
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if n == nil {
					return false
				}
				if skipSelf[n] {
					return true
				}
				switch x := n.(type) {
				case *ast.SelectorExpr:
					if sel := info.Selections[x]; sel != nil {
						if name := trackedFields[sel.Obj()]; name != "" {
							record(x.Pos(), name)
						}
					}
				case *ast.Ident:
					if obj := info.Uses[x]; obj != nil {
						if name := trackedVars[obj]; name != "" {
							record(x.Pos(), name)
						}
					}
				}
				return true
			})
		}
	}
	return seen, reads
}

func typeCheckLayoutPackage(t *testing.T) (*token.FileSet, []*ast.File, *types.Info, *types.Package) {
	t.Helper()
	return typeCheckLayoutPackageWithExtra(t, "", "")
}

func typeCheckLayoutPackageWithExtra(t *testing.T, extraName, extraSrc string) (*token.FileSet, []*ast.File, *types.Info, *types.Package) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go command unavailable: %v", err)
	}
	bp, err := build.Default.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "list", "-export", "-deps", "-f", "{{.ImportPath}}={{.Export}}", ".").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	exports := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		exports[k] = v
	}
	fs := token.NewFileSet()
	var files []*ast.File
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fs, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if extraSrc != "" {
		f, err := parser.ParseFile(fs, extraName, extraSrc, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	imp := importer.ForCompiler(fs, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})
	info := &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Types:      map[ast.Expr]types.TypeAndValue{},
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(bp.ImportPath, fs, files, info)
	if err != nil {
		t.Fatal(err)
	}
	return fs, files, info, pkg
}
