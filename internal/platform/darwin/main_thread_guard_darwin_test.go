//go:build darwin && !ios && arm64

package darwin

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
)

// TestMainThreadGuard statically guards internal/platform/darwin tests against
// calling test-aborting APIs or runtime.Goexit inside main-thread closures.
//
// Scope boundary (deliberately minimal, zero abstract interpreter):
//   - Checks direct closures, direct named function/method calls across files,
//     single-step local function variables in the same function, defer, and
//     synchronous inline wrappers (AllocsPerRun, withPool, readPasteboard).
//   - Checks both the default and ambi_metrics build views and asserts every
//     *_test.go file in the directory (including any XTestGoFiles) is covered.
//   - Does NOT model struct-field callbacks, interface dynamic dispatch,
//     closure factory return values, cross-function variable flow, generics,
//     type-conversion flow, bare returns, or late defer binding. Those dynamic
//     indirect paths remain covered by the runtime Goexit guard from #124.

const (
	darwinPkgImportPath      = "github.com/linuxsong/ambi/internal/platform/darwin"
	darwinPlatformImportPath = "github.com/linuxsong/ambi/internal/platform"
	metricsBuildTag          = "ambi_metrics"
)

type entryMode uint8

const (
	modeNone entryMode = iota
	modeGuarded
	modeBare
	modeSyncPost
)

func (m entryMode) String() string {
	switch m {
	case modeGuarded:
		return "guarded"
	case modeBare:
		return "bare"
	case modeSyncPost:
		return "sync-post"
	default:
		return "none"
	}
}

func (m entryMode) inMain() bool {
	return m == modeGuarded || m == modeBare
}

type forbiddenKind uint8

const (
	forbidNone forbiddenKind = iota
	forbidTBAbort
	forbidGoexit
	forbidMainFail
)

func (k forbiddenKind) String() string {
	switch k {
	case forbidTBAbort:
		return "tb-abort"
	case forbidGoexit:
		return "goexit"
	case forbidMainFail:
		return "mainfail"
	default:
		return "none"
	}
}

func (m entryMode) forbids(k forbiddenKind) bool {
	switch m {
	case modeGuarded:
		return k == forbidTBAbort || k == forbidGoexit
	case modeBare:
		return k == forbidTBAbort || k == forbidGoexit || k == forbidMainFail
	case modeSyncPost:
		return k == forbidMainFail
	default:
		return false
	}
}

type buildView struct {
	name string
	tags []string
}

var guardViews = []buildView{
	{name: "default", tags: nil},
	{name: metricsBuildTag, tags: []string{metricsBuildTag}},
}

type loadedPackage struct {
	view   buildView
	bp     *build.Package
	fs     *token.FileSet
	pkg    *types.Package
	files  []*ast.File
	info   *types.Info
	xpkg   *types.Package
	xfiles []*ast.File
	xinfo  *types.Info
}

type exportCache struct {
	mu     sync.Mutex
	byTags map[string]map[string]string
}

var sharedExports = exportCache{byTags: map[string]map[string]string{}}

type memoryFallbackImporter struct {
	target     *types.Package
	base       types.Importer
	targetHits *int
}

func (m memoryFallbackImporter) Import(path string) (*types.Package, error) {
	if m.target != nil && path == m.target.Path() {
		if m.targetHits != nil {
			*m.targetHits++
		}
		return m.target, nil
	}
	return m.base.Import(path)
}

func TestMainThreadGuard(t *testing.T) {
	loaded := make([]*loadedPackage, 0, len(guardViews))
	for _, view := range guardViews {
		loaded = append(loaded, loadDarwinView(t, view))
	}
	assertAllTestFilesCovered(t, loaded)

	for _, lp := range loaded {
		t.Run("RealPackage/"+lp.view.name, func(t *testing.T) {
			assertRequiredSymbols(t, loadSymbols(lp.pkg, lp.pkg))
			for _, v := range analyzeLoadedPackage(lp) {
				t.Errorf("%s", v.format())
			}
		})
	}
}

func loadDarwinView(t *testing.T, view buildView) *loadedPackage {
	t.Helper()
	ctx := build.Default
	ctx.BuildTags = slices.Clone(view.tags)
	bp, err := ctx.ImportDir(".", 0)
	if err != nil {
		t.Fatalf("import %s view: %v", view.name, err)
	}

	exports := loadExportMap(t, view.tags, collectViewDeps(bp))
	fs := token.NewFileSet()

	inPkgNames := make([]string, 0, len(bp.GoFiles)+len(bp.TestGoFiles))
	inPkgNames = append(inPkgNames, bp.GoFiles...)
	inPkgNames = append(inPkgNames, bp.TestGoFiles...)
	files := parseFileList(t, fs, inPkgNames)

	imp := importer.ForCompiler(fs, "gc", exportOpener(exports))
	info := newTypesInfo()
	pkg, err := (&types.Config{Importer: imp}).Check(darwinPkgImportPath, fs, files, info)
	if err != nil {
		t.Fatalf("type-check %s view: %v", view.name, err)
	}

	lp := &loadedPackage{view: view, bp: bp, fs: fs, pkg: pkg, files: files, info: info}
	if len(bp.XTestGoFiles) > 0 {
		xfiles := parseFileList(t, fs, bp.XTestGoFiles)
		xinfo := newTypesInfo()
		ximp := memoryFallbackImporter{target: pkg, base: imp}
		xpkg, xerr := (&types.Config{Importer: ximp}).Check(darwinPkgImportPath+"_test", fs, xfiles, xinfo)
		if xerr != nil {
			t.Fatalf("type-check %s xtest view: %v", view.name, xerr)
		}
		lp.xpkg, lp.xfiles, lp.xinfo = xpkg, xfiles, xinfo
	}
	return lp
}

func collectViewDeps(bp *build.Package) []string {
	set := map[string]struct{}{}
	for _, list := range [][]string{bp.Imports, bp.TestImports, bp.XTestImports} {
		for _, imp := range list {
			if imp != "unsafe" && imp != "C" && imp != bp.ImportPath && imp != darwinPkgImportPath {
				set[imp] = struct{}{}
			}
		}
	}
	deps := slices.Collect(maps.Keys(set))
	sort.Strings(deps)
	return deps
}

// loadExportMap caches go list -export -deps results per tag set and fetches
// only missing deps so test shuffling and -race runs stay deterministic.
func loadExportMap(t *testing.T, tags, deps []string) map[string]string {
	t.Helper()
	key := strings.Join(tags, ",")

	sharedExports.mu.Lock()
	defer sharedExports.mu.Unlock()

	entry := sharedExports.byTags[key]
	if entry == nil {
		entry = map[string]string{}
		sharedExports.byTags[key] = entry
	}
	var missing []string
	for _, dep := range deps {
		if entry[dep] == "" {
			missing = append(missing, dep)
		}
	}
	if len(missing) == 0 {
		return maps.Clone(entry)
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go command unavailable: %v", err)
	}

	args := []string{"list", "-export", "-deps"}
	if len(tags) > 0 {
		args = append(args, "-tags="+strings.Join(tags, ","))
	}
	args = append(args, "-f", "{{.ImportPath}}={{.Export}}", "--")
	args = append(args, missing...)

	out, err := exec.Command("go", args...).Output()
	if err != nil {
		stderr := ""
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = string(exitErr.Stderr)
		}
		t.Fatalf("go list exports (%s, missing=%v): %v\n%s", key, missing, err, stderr)
	}

	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if impPath, exportPath, ok := strings.Cut(sc.Text(), "="); ok && impPath != "" && exportPath != "" {
			entry[impPath] = exportPath
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan go list output: %v", err)
	}
	return maps.Clone(entry)
}

func exportOpener(exports map[string]string) func(string) (io.ReadCloser, error) {
	return func(path string) (io.ReadCloser, error) {
		if p := exports[path]; p != "" {
			return os.Open(p)
		}
		return nil, fmt.Errorf("missing export data for %q", path)
	}
}

func parseFileList(t *testing.T, fs *token.FileSet, names []string) []*ast.File {
	t.Helper()
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		f, err := parser.ParseFile(fs, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files = append(files, f)
	}
	return files
}

func newTypesInfo() *types.Info {
	return &types.Info{
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
}

func assertAllTestFilesCovered(t *testing.T, views []*loadedPackage) {
	t.Helper()
	covered := map[string]bool{}
	for _, lp := range views {
		for _, name := range lp.bp.TestGoFiles {
			covered[name] = true
		}
		for _, name := range lp.bp.XTestGoFiles {
			covered[name] = true
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read darwin package dir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		if !covered[name] {
			t.Errorf("test file %s is not covered by any checked build-tag view", name)
		}
	}
}

type guardSymbols struct {
	pkg                *types.Package
	testingTB          *types.Interface
	platformIface      *types.Interface
	postMethod         *types.Func
	runMethod          *types.Func
	readPasteboardFn   *types.Func
	drainPostedFn      *types.Func
	drainPostedBatchFn *types.Func
	mainFailFn         *types.Func
	mainFatalfFn       *types.Func
	onMainFn           *types.Func
	onAnyMainFn        *types.Func
	dispatchMainFn     *types.Func
	whenMenuOpensFn    *types.Func
	withPoolFn         *types.Func
	drainAppQueueFn    *types.Func
	guiVar             *types.Var
	nonGUIMainQueueVar *types.Var
	mainPumpDeadVar    *types.Var
}

func loadSymbols(targetPkg, importRoot *types.Package) guardSymbols {
	s := guardSymbols{pkg: targetPkg}
	if testingPkg := findImportedPkg(importRoot, "testing"); testingPkg != nil {
		if obj := testingPkg.Scope().Lookup("TB"); obj != nil {
			s.testingTB, _ = obj.Type().Underlying().(*types.Interface)
		}
	}
	if platPkg := findImportedPkg(importRoot, darwinPlatformImportPath); platPkg != nil {
		if obj := platPkg.Scope().Lookup("Platform"); obj != nil {
			s.platformIface, _ = obj.Type().Underlying().(*types.Interface)
		}
	}
	scope := targetPkg.Scope()
	s.mainFailFn, _ = scope.Lookup("mainFail").(*types.Func)
	s.mainFatalfFn, _ = scope.Lookup("mainFatalf").(*types.Func)
	s.onMainFn, _ = scope.Lookup("onMain").(*types.Func)
	s.onAnyMainFn, _ = scope.Lookup("onAnyMain").(*types.Func)
	s.dispatchMainFn, _ = scope.Lookup("dispatchMain").(*types.Func)
	s.whenMenuOpensFn, _ = scope.Lookup("whenMenuOpens").(*types.Func)
	s.withPoolFn, _ = scope.Lookup("withPool").(*types.Func)
	s.drainAppQueueFn, _ = scope.Lookup("drainAppQueue").(*types.Func)
	s.guiVar, _ = scope.Lookup("gui").(*types.Var)
	s.nonGUIMainQueueVar, _ = scope.Lookup("nonGUIMainQueue").(*types.Var)
	s.mainPumpDeadVar, _ = scope.Lookup("mainPumpDead").(*types.Var)

	if appObj, ok := scope.Lookup("app").(*types.TypeName); ok {
		if named, ok := appObj.Type().(*types.Named); ok {
			ptr := types.NewPointer(named)
			s.postMethod = lookupMethod(ptr, targetPkg, "Post")
			s.runMethod = lookupMethod(ptr, targetPkg, "Run")
			s.readPasteboardFn = lookupMethod(ptr, targetPkg, "readPasteboard")
			s.drainPostedFn = lookupMethod(ptr, targetPkg, "drainPosted")
			s.drainPostedBatchFn = lookupMethod(ptr, targetPkg, "drainPostedBatch")
		}
	}
	return s
}

func findImportedPkg(root *types.Package, targetPath string) *types.Package {
	seen := map[*types.Package]bool{}
	queue := []*types.Package{root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil || seen[cur] {
			continue
		}
		seen[cur] = true
		if cur.Path() == targetPath {
			return cur
		}
		queue = append(queue, cur.Imports()...)
	}
	return nil
}

func lookupMethod(typ types.Type, pkg *types.Package, name string) *types.Func {
	obj, _, _ := types.LookupFieldOrMethod(typ, false, pkg, name)
	fn, _ := obj.(*types.Func)
	return fn
}

type violation struct {
	pos  token.Position
	mode entryMode
	name string
	kind forbiddenKind
	via  []string
}

type violationKey struct {
	file string
	line int
	col  int
	mode entryMode
	kind forbiddenKind
}

func (v violation) format() string {
	if len(v.via) == 0 {
		return fmt.Sprintf("%s: forbidden %s (%s) inside %s context", v.pos, v.name, v.kind, v.mode)
	}
	return fmt.Sprintf("%s: forbidden %s (%s) inside %s context (via %s)", v.pos, v.name, v.kind, v.mode, strings.Join(v.via, " -> "))
}

func assertRequiredSymbols(t *testing.T, s guardSymbols) {
	t.Helper()
	checks := []struct {
		name string
		ok   bool
	}{
		{"testing.TB", s.testingTB != nil},
		{"platform.Platform", s.platformIface != nil},
		{"onMain", s.onMainFn != nil},
		{"onAnyMain", s.onAnyMainFn != nil},
		{"dispatchMain", s.dispatchMainFn != nil},
		{"whenMenuOpens", s.whenMenuOpensFn != nil},
		{"mainFail", s.mainFailFn != nil},
		{"mainFatalf", s.mainFatalfFn != nil},
		{"withPool", s.withPoolFn != nil},
		{"drainAppQueue", s.drainAppQueueFn != nil},
		{"gui", s.guiVar != nil},
		{"nonGUIMainQueue", s.nonGUIMainQueueVar != nil},
		{"mainPumpDead", s.mainPumpDeadVar != nil},
		{"(*app).Post", s.postMethod != nil},
		{"(*app).Run", s.runMethod != nil},
		{"(*app).readPasteboard", s.readPasteboardFn != nil},
		{"(*app).drainPosted", s.drainPostedFn != nil},
		{"(*app).drainPostedBatch", s.drainPostedBatchFn != nil},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("required guard symbol %s not found; update main_thread_guard_darwin_test.go", c.name)
		}
	}
}

type localFn struct {
	lit      *ast.FuncLit
	fn       *types.Func
	recvType types.Type
	forbid   forbiddenKind
	name     string
}

type syncMeta struct {
	drained map[*types.Var]bool
	guiVars map[*types.Var]bool
}

type visitKey struct {
	mode entryMode
	node ast.Node
}

type entrySpec struct {
	mode      entryMode
	fnArg     int
	deadArg   int
	recvExpr  ast.Expr
	recvIface bool
	isPost    bool
}

type mainGuard struct {
	fs        *token.FileSet
	info      *types.Info
	syms      guardSymbols
	files     []*ast.File
	funcDecls map[*types.Func]*ast.FuncDecl
	params    map[*types.Var]bool
	visited   map[visitKey]bool
	seen      map[violationKey]bool
	viols     []violation
}

func analyzeLoadedPackage(lp *loadedPackage) []violation {
	g := newMainGuard(lp.fs, lp.info, loadSymbols(lp.pkg, lp.pkg), lp.files)
	viols := g.run()
	if len(lp.xfiles) > 0 && lp.xpkg != nil {
		xg := newMainGuard(lp.fs, lp.xinfo, loadSymbols(lp.pkg, lp.xpkg), lp.xfiles)
		viols = append(viols, xg.run()...)
	}
	return viols
}

func newMainGuard(fs *token.FileSet, info *types.Info, syms guardSymbols, files []*ast.File) *mainGuard {
	return &mainGuard{
		fs:        fs,
		info:      info,
		syms:      syms,
		files:     files,
		funcDecls: map[*types.Func]*ast.FuncDecl{},
		params:    map[*types.Var]bool{},
		visited:   map[visitKey]bool{},
		seen:      map[violationKey]bool{},
	}
}

func (g *mainGuard) run() []violation {
	for _, f := range g.files {
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				if obj, ok := g.info.Defs[fn.Name].(*types.Func); ok {
					g.funcDecls[obj] = fn
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				g.recordParams(x.Recv)
				g.recordParams(x.Type.Params)
			case *ast.FuncLit:
				g.recordParams(x.Type.Params)
			}
			return true
		})
	}
	for _, f := range g.files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || g.isEntryPrimitiveDecl(fn) {
				continue
			}
			locals := g.collectLocalFns(fn.Body, nil)
			meta := g.collectTopLevelDrained(fn.Body)
			g.walk(fn.Body, modeNone, locals, meta, nil)
		}
	}
	sort.Slice(g.viols, func(i, j int) bool {
		pi, pj := g.viols[i].pos, g.viols[j].pos
		if pi.Filename != pj.Filename {
			return pi.Filename < pj.Filename
		}
		if pi.Line != pj.Line {
			return pi.Line < pj.Line
		}
		if pi.Column != pj.Column {
			return pi.Column < pj.Column
		}
		return g.viols[i].mode < g.viols[j].mode
	})
	return g.viols
}

func (g *mainGuard) recordParams(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		for _, name := range field.Names {
			if v, ok := g.info.Defs[name].(*types.Var); ok {
				g.params[v] = true
			}
		}
	}
}

func (g *mainGuard) isEntryPrimitiveDecl(fn *ast.FuncDecl) bool {
	obj, _ := g.info.Defs[fn.Name].(*types.Func)
	return obj != nil && (obj == g.syms.onMainFn || obj == g.syms.onAnyMainFn || obj == g.syms.dispatchMainFn || obj == g.syms.whenMenuOpensFn)
}

func (g *mainGuard) collectLocalFns(body *ast.BlockStmt, outer map[*types.Var][]localFn) map[*types.Var][]localFn {
	locals := maps.Clone(outer)
	if locals == nil {
		locals = map[*types.Var][]localFn{}
	}
	if body == nil {
		return locals
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isLit := n.(*ast.FuncLit); isLit {
			return false
		}
		switch x := n.(type) {
		case *ast.ValueSpec:
			for i, name := range x.Names {
				if i < len(x.Values) {
					if v, ok := g.info.Defs[name].(*types.Var); ok && g.isLocalVar(v) {
						g.recordLocalFn(locals, v, x.Values[i])
					}
				}
			}
		case *ast.AssignStmt:
			if (x.Tok != token.DEFINE && x.Tok != token.ASSIGN) || len(x.Lhs) != len(x.Rhs) {
				return true
			}
			for i, lhs := range x.Lhs {
				if v := g.lhsLocalVar(lhs); v != nil {
					g.recordLocalFn(locals, v, x.Rhs[i])
				}
			}
		}
		return true
	})
	return locals
}

func (g *mainGuard) recordLocalFn(locals map[*types.Var][]localFn, v *types.Var, rhs ast.Expr) {
	var lf localFn
	switch r := unwrapParens(rhs).(type) {
	case *ast.FuncLit:
		lf = localFn{lit: r}
	case *ast.Ident:
		fn, ok := g.info.Uses[r].(*types.Func)
		if !ok {
			return
		}
		kind, name := g.classifyForbidden(fn, nil)
		lf = localFn{fn: fn, forbid: kind, name: name}
	case *ast.SelectorExpr:
		if sel := g.info.Selections[r]; sel != nil {
			fn, ok := sel.Obj().(*types.Func)
			if !ok {
				return
			}
			kind, name := g.classifyForbidden(fn, sel.Recv())
			lf = localFn{fn: fn, recvType: sel.Recv(), forbid: kind, name: name}
		} else if fn, ok := g.info.Uses[r.Sel].(*types.Func); ok {
			kind, name := g.classifyForbidden(fn, nil)
			lf = localFn{fn: fn, forbid: kind, name: name}
		} else {
			return
		}
	default:
		return
	}
	if slices.Contains(locals[v], lf) {
		return
	}
	locals[v] = append(slices.Clip(locals[v]), lf)
}

// collectTopLevelDrained gathers local app vars drained directly in body
// without crossing FuncLit, GoStmt, detached callback, or main-queue boundaries.
func (g *mainGuard) collectTopLevelDrained(body *ast.BlockStmt) syncMeta {
	meta := syncMeta{drained: map[*types.Var]bool{}, guiVars: map[*types.Var]bool{}}
	if body == nil {
		return meta
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncLit, *ast.GoStmt:
			return false
		case *ast.SendStmt:
			if g.isNonGUIMainQueueSend(x) {
				return false
			}
		case *ast.ValueSpec:
			for i, name := range x.Names {
				if i < len(x.Values) {
					if v, ok := g.info.Defs[name].(*types.Var); ok && g.isLocalVar(v) && g.isGUIVar(g.varObj(unwrapParens(x.Values[i]))) {
						meta.guiVars[v] = true
					}
				}
			}
		case *ast.AssignStmt:
			if (x.Tok == token.DEFINE || x.Tok == token.ASSIGN) && len(x.Lhs) == len(x.Rhs) {
				for i, lhs := range x.Lhs {
					if v := g.lhsLocalVar(lhs); v != nil && g.isGUIVar(g.varObj(unwrapParens(x.Rhs[i]))) {
						meta.guiVars[v] = true
					}
				}
			}
		case *ast.CallExpr:
			if _, ok := g.detachedCallbackArg(x); ok {
				return false
			}
			if _, ok := g.matchEntry(x); ok {
				return false
			}
			if v := g.drainTargetVar(x); g.isLocalVar(v) {
				meta.drained[v] = true
			}
		}
		return true
	})
	return meta
}

func mergeSyncMeta(parent, child syncMeta) syncMeta {
	drained := maps.Clone(child.drained)
	if drained == nil {
		drained = map[*types.Var]bool{}
	}
	maps.Copy(drained, parent.drained)
	guiVars := maps.Clone(child.guiVars)
	if guiVars == nil {
		guiVars = map[*types.Var]bool{}
	}
	maps.Copy(guiVars, parent.guiVars)
	return syncMeta{drained: drained, guiVars: guiVars}
}

func (g *mainGuard) drainTargetVar(call *ast.CallExpr) *types.Var {
	fn := g.calleeFunc(call.Fun)
	if fn == nil {
		return nil
	}
	switch {
	case fn == g.syms.drainPostedFn || fn == g.syms.drainPostedBatchFn:
		if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
			if infoSel := g.info.Selections[sel]; infoSel != nil {
				return g.varObj(unwrapParens(sel.X))
			}
		}
	case fn == g.syms.drainAppQueueFn && len(call.Args) > 0:
		return g.varObj(unwrapParens(call.Args[0]))
	}
	return nil
}

func (g *mainGuard) walk(node ast.Node, mode entryMode, locals map[*types.Var][]localFn, meta syncMeta, chain []string) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncLit:
			// Scan nested FuncLits independently at modeNone so nested main-thread
			// entries (e.g. inside OpenFiles callbacks or go foo(func(){ onMain(...) }))
			// are never skipped.
			g.enterLit(x, modeNone, locals, meta, nil)
			return false
		case *ast.DeferStmt:
			g.walkCall(x.Call, mode, locals, meta, chain)
			return false
		case *ast.GoStmt:
			g.walk(x.Call.Fun, mode, locals, meta, chain)
			for _, arg := range x.Call.Args {
				g.walk(arg, mode, locals, meta, chain)
			}
			return false
		case *ast.SendStmt:
			g.walk(x.Chan, mode, locals, meta, chain)
			if g.isNonGUIMainQueueSend(x) {
				g.walkNonLitExpr(x.Value, mode, locals, meta, chain)
				g.enterTarget(x.Value, x.Value.Pos(), modeBare, locals, syncMeta{}, appendChain(chain, "nonGUIMainQueue"))
			} else {
				g.walk(x.Value, mode, locals, meta, chain)
			}
			return false
		case *ast.CallExpr:
			g.walkCall(x, mode, locals, meta, chain)
			return false
		}
		return true
	})
}

func (g *mainGuard) walkNonLitExpr(expr ast.Expr, mode entryMode, locals map[*types.Var][]localFn, meta syncMeta, chain []string) {
	if _, isLit := unwrapParens(expr).(*ast.FuncLit); !isLit {
		g.walk(expr, mode, locals, meta, chain)
	}
}

func (g *mainGuard) walkCall(call *ast.CallExpr, mode entryMode, locals map[*types.Var][]localFn, meta syncMeta, chain []string) {
	if detachedIdx, ok := g.detachedCallbackArg(call); ok {
		g.walkNonLitExpr(call.Fun, mode, locals, meta, chain)
		for i, arg := range call.Args {
			if i == detachedIdx {
				// FuncLit enters modeNone via walk; non-FuncLit evaluates synchronously in mode.
				g.walk(arg, mode, locals, meta, chain)
				continue
			}
			g.walk(arg, mode, locals, meta, chain)
		}
		return
	}
	if passIdx, ok := g.passthroughCallbackArg(call); ok {
		g.walkNonLitExpr(call.Fun, mode, locals, meta, chain)
		for i, arg := range call.Args {
			if i == passIdx {
				g.walkNonLitExpr(arg, mode, locals, meta, chain)
				g.enterTarget(arg, arg.Pos(), mode, locals, meta, appendChain(chain, g.callLabel(call)))
				continue
			}
			g.walk(arg, mode, locals, meta, chain)
		}
		return
	}
	if spec, ok := g.matchEntry(call); ok {
		g.walkNonLitExpr(call.Fun, mode, locals, meta, chain)
		for i, arg := range call.Args {
			if i != spec.fnArg {
				g.walk(arg, mode, locals, meta, chain)
			}
		}
		if spec.fnArg >= len(call.Args) {
			return
		}
		fnArg := call.Args[spec.fnArg]
		if spec.deadArg >= 0 && g.isIsolatedDispatch(call, spec.deadArg, locals, meta) {
			g.walk(fnArg, mode, locals, meta, chain)
			return
		}
		g.walkNonLitExpr(fnArg, mode, locals, meta, chain)
		nextMode := spec.mode
		nextMeta := syncMeta{}
		if spec.isPost && g.isSyncPostEligible(mode, spec.recvExpr, meta) {
			nextMode = modeSyncPost
			nextMeta = meta
		}
		g.enterTarget(fnArg, fnArg.Pos(), nextMode, locals, nextMeta, appendChain(chain, g.callLabel(call)))
		return
	}

	g.walkNonLitExpr(call.Fun, mode, locals, meta, chain)
	for _, arg := range call.Args {
		g.walk(arg, mode, locals, meta, chain)
	}
	if mode == modeNone {
		if lit, ok := unwrapParens(call.Fun).(*ast.FuncLit); ok {
			g.enterLit(lit, modeNone, locals, meta, nil)
		}
		return
	}
	g.enterTarget(call.Fun, call.Pos(), mode, locals, meta, chain)
}

func (g *mainGuard) enterLit(lit *ast.FuncLit, mode entryMode, locals map[*types.Var][]localFn, parentMeta syncMeta, chain []string) {
	if lit == nil || lit.Body == nil {
		return
	}
	vk := visitKey{mode: mode, node: lit}
	if g.visited[vk] {
		return
	}
	g.visited[vk] = true
	litMeta := g.collectTopLevelDrained(lit.Body)
	if mode == modeSyncPost {
		litMeta = mergeSyncMeta(parentMeta, litMeta)
	} else if len(parentMeta.guiVars) > 0 {
		// Always inherit parent guiVars across closures while keeping drained
		// scoped strictly to the owning block unless mode == modeSyncPost.
		guiVars := maps.Clone(litMeta.guiVars)
		if guiVars == nil {
			guiVars = map[*types.Var]bool{}
		}
		maps.Copy(guiVars, parentMeta.guiVars)
		litMeta.guiVars = guiVars
	}
	g.walk(lit.Body, mode, g.collectLocalFns(lit.Body, locals), litMeta, chain)
}

func (g *mainGuard) enterTarget(expr ast.Expr, pos token.Pos, mode entryMode, locals map[*types.Var][]localFn, meta syncMeta, chain []string) {
	switch x := unwrapParens(expr).(type) {
	case *ast.FuncLit:
		g.enterLit(x, mode, locals, meta, chain)
	case *ast.Ident:
		if fn, ok := g.info.Uses[x].(*types.Func); ok {
			g.enterFunc(fn, nil, pos, mode, chain)
			return
		}
		if v := g.varObj(x); v != nil {
			for _, lf := range locals[v] {
				g.enterLocalFn(lf, pos, mode, locals, meta, chain)
			}
		}
	case *ast.SelectorExpr:
		if sel := g.info.Selections[x]; sel != nil {
			if fn, ok := sel.Obj().(*types.Func); ok {
				g.enterFunc(fn, sel.Recv(), pos, mode, chain)
			}
			return
		}
		if fn, ok := g.info.Uses[x.Sel].(*types.Func); ok {
			g.enterFunc(fn, nil, pos, mode, chain)
		}
	}
}

func (g *mainGuard) enterLocalFn(lf localFn, pos token.Pos, mode entryMode, locals map[*types.Var][]localFn, meta syncMeta, chain []string) {
	if lf.forbid != forbidNone {
		if mode.forbids(lf.forbid) {
			g.record(pos, mode, lf.name, lf.forbid, chain)
		}
		return
	}
	if lf.lit != nil {
		g.enterLit(lf.lit, mode, locals, meta, chain)
		return
	}
	if lf.fn != nil {
		g.enterFunc(lf.fn, lf.recvType, pos, mode, chain)
	}
}

func (g *mainGuard) enterFunc(fn *types.Func, recv types.Type, pos token.Pos, mode entryMode, chain []string) {
	if kind, name := g.classifyForbidden(fn, recv); kind != forbidNone {
		if mode.forbids(kind) {
			g.record(pos, mode, name, kind, chain)
		}
		return
	}
	decl := g.funcDecls[fn]
	if decl == nil || decl.Body == nil || g.isEntryPrimitiveDecl(decl) {
		return
	}
	vk := visitKey{mode: mode, node: decl}
	if g.visited[vk] {
		return
	}
	g.visited[vk] = true
	g.walk(decl.Body, mode, g.collectLocalFns(decl.Body, nil), g.collectTopLevelDrained(decl.Body), appendChain(chain, decl.Name.Name))
}

func (g *mainGuard) matchEntry(call *ast.CallExpr) (entrySpec, bool) {
	switch x := unwrapParens(call.Fun).(type) {
	case *ast.Ident:
		fn, _ := g.info.Uses[x].(*types.Func)
		return g.matchEntryFunc(fn, nil, false, false)
	case *ast.SelectorExpr:
		if sel := g.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			isME := sel.Kind() == types.MethodExpr
			recv := x.X
			if isME && len(call.Args) > 0 {
				recv = call.Args[0]
			}
			_, isIface := sel.Recv().Underlying().(*types.Interface)
			if g.isPlatformMethod(sel.Recv(), fn, "Post") {
				return entrySpec{mode: modeBare, fnArg: methodArgIdx(isME), deadArg: -1, recvExpr: recv, recvIface: isIface, isPost: true}, true
			}
			if g.isPlatformMethod(sel.Recv(), fn, "Run") {
				return entrySpec{mode: modeBare, fnArg: methodArgIdx(isME), deadArg: -1, recvExpr: recv, recvIface: isIface}, true
			}
			return g.matchEntryFunc(fn, recv, isME, isIface)
		}
		fn, _ := g.info.Uses[x.Sel].(*types.Func)
		return g.matchEntryFunc(fn, nil, false, false)
	default:
		return entrySpec{}, false
	}
}

func (g *mainGuard) matchEntryFunc(fn *types.Func, recv ast.Expr, isME, recvIface bool) (entrySpec, bool) {
	switch fn {
	case nil:
		return entrySpec{}, false
	case g.syms.onMainFn, g.syms.onAnyMainFn:
		return entrySpec{mode: modeGuarded, fnArg: 1, deadArg: -1}, true
	case g.syms.dispatchMainFn:
		return entrySpec{mode: modeGuarded, fnArg: 6, deadArg: 1}, true
	case g.syms.whenMenuOpensFn:
		return entrySpec{mode: modeBare, fnArg: 1, deadArg: -1}, true
	case g.syms.postMethod:
		return entrySpec{mode: modeBare, fnArg: methodArgIdx(isME), deadArg: -1, recvExpr: recv, recvIface: recvIface, isPost: true}, true
	case g.syms.runMethod:
		return entrySpec{mode: modeBare, fnArg: methodArgIdx(isME), deadArg: -1, recvExpr: recv, recvIface: recvIface}, true
	default:
		return entrySpec{}, false
	}
}

func (g *mainGuard) isIsolatedDispatch(call *ast.CallExpr, deadArg int, locals map[*types.Var][]localFn, meta syncMeta) bool {
	if deadArg >= len(call.Args) || !g.isLocalAtomicBoolAddr(call.Args[deadArg]) {
		return false
	}
	return len(call.Args) <= 2 || !g.enqueueMayHitMain(call.Args[2], locals, meta, map[*ast.BlockStmt]bool{})
}

func (g *mainGuard) isLocalAtomicBoolAddr(expr ast.Expr) bool {
	u, ok := unwrapParens(expr).(*ast.UnaryExpr)
	if !ok || u.Op != token.AND {
		return false
	}
	v := g.varObj(unwrapParens(u.X))
	if v == nil || v == g.syms.mainPumpDeadVar || !g.isLocalVar(v) {
		return false
	}
	named, ok := types.Unalias(v.Type()).(*types.Named)
	return ok && named.Obj() != nil && named.Obj().Pkg() != nil &&
		named.Obj().Pkg().Path() == "sync/atomic" && named.Obj().Name() == "Bool"
}

func (g *mainGuard) enqueueMayHitMain(expr ast.Expr, locals map[*types.Var][]localFn, meta syncMeta, seen map[*ast.BlockStmt]bool) bool {
	switch x := unwrapParens(expr).(type) {
	case *ast.FuncLit:
		return g.enqueueBodyHitsMain(x.Body, locals, meta, seen)
	case *ast.SelectorExpr:
		var fn *types.Func
		var recv types.Type
		if sel := g.info.Selections[x]; sel != nil {
			fn, _ = sel.Obj().(*types.Func)
			recv = sel.Recv()
		} else {
			fn, _ = g.info.Uses[x.Sel].(*types.Func)
		}
		if g.isMainPostFunc(fn, recv) {
			return true
		}
		if decl := g.funcDecls[fn]; decl != nil {
			return g.enqueueBodyHitsMain(decl.Body, nil, syncMeta{}, seen)
		}
		return false
	case *ast.Ident:
		if fn, ok := g.info.Uses[x].(*types.Func); ok {
			if decl := g.funcDecls[fn]; decl != nil {
				return g.enqueueBodyHitsMain(decl.Body, nil, syncMeta{}, seen)
			}
			return false
		}
		if v := g.varObj(x); v != nil {
			for _, lf := range locals[v] {
				if lf.lit != nil && g.enqueueBodyHitsMain(lf.lit.Body, locals, meta, seen) {
					return true
				}
				if g.isMainPostFunc(lf.fn, lf.recvType) {
					return true
				}
				if lf.fn != nil {
					if decl := g.funcDecls[lf.fn]; decl != nil && g.enqueueBodyHitsMain(decl.Body, nil, syncMeta{}, seen) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (g *mainGuard) isMainPostFunc(fn *types.Func, recv types.Type) bool {
	return fn != nil && (fn == g.syms.postMethod || g.isPlatformMethod(recv, fn, "Post"))
}

func (g *mainGuard) enqueueBodyHitsMain(body *ast.BlockStmt, locals map[*types.Var][]localFn, parentMeta syncMeta, seen map[*ast.BlockStmt]bool) bool {
	if body == nil || seen[body] {
		return false
	}
	seen[body] = true
	bodyLocals := g.collectLocalFns(body, locals)
	meta := mergeSyncMeta(parentMeta, g.collectTopLevelDrained(body))
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.SendStmt:
			if g.isNonGUIMainQueueSend(x) {
				hit = true
				return false
			}
		case *ast.CallExpr:
			spec, ok := g.matchEntry(x)
			if !ok {
				if g.enqueueMayHitMain(x.Fun, bodyLocals, meta, seen) {
					hit = true
					return false
				}
				return true
			}
			if !spec.isPost {
				hit = true
				return false
			}
			recvVar := g.varObj(unwrapParens(spec.recvExpr))
			if spec.recvIface || !g.isLocalVar(recvVar) || g.isGUIVar(recvVar) || meta.guiVars[recvVar] {
				hit = true
				return false
			}
		}
		return true
	})
	return hit
}

func (g *mainGuard) isGUIVar(v *types.Var) bool {
	return g.syms.guiVar != nil && v == g.syms.guiVar
}

func (g *mainGuard) isSyncPostEligible(mode entryMode, recv ast.Expr, meta syncMeta) bool {
	if mode.inMain() || recv == nil {
		return false
	}
	v := g.varObj(unwrapParens(recv))
	return g.isLocalVar(v) && !g.isGUIVar(v) && !meta.guiVars[v] && meta.drained[v]
}

func (g *mainGuard) detachedCallbackArg(call *ast.CallExpr) (int, bool) {
	switch x := unwrapParens(call.Fun).(type) {
	case *ast.Ident:
		if isPkgFunc(g.info.Uses[x], "time", "AfterFunc") {
			return 1, true
		}
	case *ast.SelectorExpr:
		if sel := g.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			if fn == nil || !g.isTestingTB(sel.Recv()) {
				return -1, false
			}
			switch fn.Name() {
			case "Cleanup", "Fuzz":
				return methodArgIdx(sel.Kind() == types.MethodExpr), true
			case "Run":
				return methodArgIdx(sel.Kind() == types.MethodExpr) + 1, true
			}
			return -1, false
		}
		if isPkgFunc(g.info.Uses[x.Sel], "time", "AfterFunc") {
			return 1, true
		}
	}
	return -1, false
}

func (g *mainGuard) passthroughCallbackArg(call *ast.CallExpr) (int, bool) {
	switch x := unwrapParens(call.Fun).(type) {
	case *ast.Ident:
		obj := g.info.Uses[x]
		if fn, ok := obj.(*types.Func); ok && fn == g.syms.withPoolFn {
			return 0, true
		}
		if isPkgFunc(obj, "testing", "AllocsPerRun") {
			return 1, true
		}
	case *ast.SelectorExpr:
		if sel := g.info.Selections[x]; sel != nil {
			if fn, ok := sel.Obj().(*types.Func); ok && fn == g.syms.readPasteboardFn {
				return methodArgIdx(sel.Kind() == types.MethodExpr), true
			}
			return -1, false
		}
		obj := g.info.Uses[x.Sel]
		if fn, ok := obj.(*types.Func); ok && fn == g.syms.withPoolFn {
			return 0, true
		}
		if isPkgFunc(obj, "testing", "AllocsPerRun") {
			return 1, true
		}
	}
	return -1, false
}

func (g *mainGuard) classifyForbidden(fn *types.Func, recv types.Type) (forbiddenKind, string) {
	if fn == nil {
		return forbidNone, ""
	}
	if fn == g.syms.mainFailFn || fn == g.syms.mainFatalfFn {
		return forbidMainFail, fn.Name()
	}
	if isPkgFunc(fn, "runtime", "Goexit") {
		return forbidGoexit, "runtime.Goexit"
	}
	if isTBAbortMethod(fn.Name()) && g.isTestingTB(recv) {
		return forbidTBAbort, recv.String() + "." + fn.Name()
	}
	return forbidNone, ""
}

func isTBAbortMethod(name string) bool {
	switch name {
	case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow":
		return true
	default:
		return false
	}
}

func (g *mainGuard) isTestingTB(recv types.Type) bool {
	return g.syms.testingTB != nil && recv != nil &&
		(types.Implements(recv, g.syms.testingTB) || types.Implements(types.NewPointer(recv), g.syms.testingTB))
}

func (g *mainGuard) isPlatformMethod(recv types.Type, fn *types.Func, name string) bool {
	return fn != nil && fn.Name() == name && g.syms.platformIface != nil && recv != nil &&
		(types.Implements(recv, g.syms.platformIface) || types.Implements(types.NewPointer(recv), g.syms.platformIface))
}

func (g *mainGuard) isNonGUIMainQueueSend(stmt *ast.SendStmt) bool {
	return g.syms.nonGUIMainQueueVar != nil && g.varObj(unwrapParens(stmt.Chan)) == g.syms.nonGUIMainQueueVar
}

func (g *mainGuard) isLocalVar(v *types.Var) bool {
	return v != nil && !v.IsField() && v.Parent() != nil &&
		(v.Pkg() == nil || v.Parent() != v.Pkg().Scope()) && !g.params[v]
}

func (g *mainGuard) lhsLocalVar(expr ast.Expr) *types.Var {
	id, ok := unwrapParens(expr).(*ast.Ident)
	if !ok {
		return nil
	}
	if v, ok := g.info.Defs[id].(*types.Var); ok && g.isLocalVar(v) {
		return v
	}
	if v, ok := g.info.Uses[id].(*types.Var); ok && g.isLocalVar(v) {
		return v
	}
	return nil
}

func (g *mainGuard) varObj(expr ast.Expr) *types.Var {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return nil
	}
	v, _ := g.info.Uses[id].(*types.Var)
	return v
}

func (g *mainGuard) calleeFunc(fun ast.Expr) *types.Func {
	switch x := unwrapParens(fun).(type) {
	case *ast.Ident:
		fn, _ := g.info.Uses[x].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		if sel := g.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			return fn
		}
		fn, _ := g.info.Uses[x.Sel].(*types.Func)
		return fn
	default:
		return nil
	}
}

func (g *mainGuard) callLabel(call *ast.CallExpr) string {
	switch x := unwrapParens(call.Fun).(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	default:
		return "call"
	}
}

func (g *mainGuard) record(pos token.Pos, mode entryMode, name string, kind forbiddenKind, chain []string) {
	p := g.fs.Position(pos)
	k := violationKey{file: p.Filename, line: p.Line, col: p.Column, mode: mode, kind: kind}
	if g.seen[k] {
		return
	}
	g.seen[k] = true
	g.viols = append(g.viols, violation{pos: p, mode: mode, name: name, kind: kind, via: slices.Clone(chain)})
}

func isPkgFunc(obj types.Object, pkgPath, name string) bool {
	fn, ok := obj.(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath && fn.Name() == name
}

func methodArgIdx(isME bool) int {
	if isME {
		return 1
	}
	return 0
}

func unwrapParens(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func appendChain(chain []string, label string) []string {
	out := make([]string, len(chain)+1)
	copy(out, chain)
	out[len(chain)] = label
	return out
}

// --- Synthetic positive/negative matrix with exact line annotations ---

const syntheticHarnessSrc = `package darwin

import (
	"sync/atomic"
	"testing"
	"time"
)

type app struct{}

func (a *app) Post(fn func())               {}
func (a *app) Run(ready func()) error       { return nil }
func (a *app) readPasteboard(read func())   {}
func (a *app) drainPosted()                 {}
func (a *app) drainPostedBatch(wake func()) {}

var (
	gui             *app
	nonGUIMainQueue = make(chan func(), 1)
	mainPumpDead    atomic.Bool
)

func mainFail(args ...any)                  {}
func mainFatalf(format string, args ...any) {}
func onMain(t *testing.T, fn func())        {}
func onAnyMain(t *testing.T, fn func())     {}
func whenMenuOpens(menu int, fn func())     {}
func withPool(fn func())                    {}
func drainAppQueue(a *app)                  {}
func dispatchMain(tb testing.TB, dead *atomic.Bool, enqueue func(func()), timeout time.Duration, checkHidden bool, label string, fn func()) {
}
`

var wantLineRe = regexp.MustCompile(`//\s*want:\s*(.+)$`)

type wantKey struct {
	file string
	line int
	mode string
	kind string
}

func assertAnnotatedViolations(t *testing.T, files map[string]string, got []violation) {
	t.Helper()
	want := map[wantKey]int{}
	for name, src := range files {
		for i, line := range strings.Split(src, "\n") {
			m := wantLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			for spec := range strings.SplitSeq(m[1], ",") {
				fields := strings.Fields(spec)
				if len(fields) != 2 {
					t.Fatalf("%s:%d: malformed want annotation %q", name, i+1, spec)
				}
				want[wantKey{file: name, line: i + 1, mode: fields[0], kind: fields[1]}]++
			}
		}
	}
	actual := map[wantKey]int{}
	for _, v := range got {
		actual[wantKey{file: v.pos.Filename, line: v.pos.Line, mode: v.mode.String(), kind: v.kind.String()}]++
	}
	for k, wc := range want {
		if actual[k] != wc {
			t.Errorf("expected violation %s:%d [%s %s] count=%d, got=%d", k.file, k.line, k.mode, k.kind, wc, actual[k])
		}
	}
	for k, ac := range actual {
		if want[k] != ac {
			t.Errorf("unexpected violation %s:%d [%s %s] count=%d, want=%d", k.file, k.line, k.mode, k.kind, ac, want[k])
		}
	}
	if t.Failed() {
		for _, v := range got {
			t.Logf("actual: %s", v.format())
		}
	}
}

func checkSynthetic(t *testing.T, extra map[string]string) []violation {
	t.Helper()
	exports := loadExportMap(t, nil, []string{"sync/atomic", "testing", "time", "runtime", darwinPlatformImportPath})
	fs := token.NewFileSet()
	all := map[string]string{"harness_test.go": syntheticHarnessSrc}
	maps.Copy(all, extra)

	names := slices.Collect(maps.Keys(all))
	sort.Strings(names)
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		f, err := parser.ParseFile(fs, name, all[name], 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files = append(files, f)
	}
	info := newTypesInfo()
	imp := importer.ForCompiler(fs, "gc", exportOpener(exports))
	pkg, err := (&types.Config{Importer: imp}).Check("example.com/synth/darwin", fs, files, info)
	if err != nil {
		t.Fatalf("type-check synthetic: %v", err)
	}
	return newMainGuard(fs, info, loadSymbols(pkg, pkg), files).run()
}

func checkSyntheticWithXTest(t *testing.T, xtestSrc string) []violation {
	t.Helper()
	exports := loadExportMap(t, nil, []string{"sync/atomic", "testing", "time", "runtime", darwinPlatformImportPath})
	fs := token.NewFileSet()
	harness, err := parser.ParseFile(fs, "harness_test.go", syntheticHarnessSrc+"\nvar ExportedGUI = &app{}\n", 0)
	if err != nil {
		t.Fatalf("parse harness: %v", err)
	}
	info := newTypesInfo()
	imp := importer.ForCompiler(fs, "gc", exportOpener(exports))
	pkg, err := (&types.Config{Importer: imp}).Check("example.com/synth/darwin", fs, []*ast.File{harness}, info)
	if err != nil {
		t.Fatalf("type-check synth pkg: %v", err)
	}
	xf, err := parser.ParseFile(fs, "ext_test.go", xtestSrc, 0)
	if err != nil {
		t.Fatalf("parse xtest: %v", err)
	}
	xinfo := newTypesInfo()
	var targetHits int
	xpkg, err := (&types.Config{Importer: memoryFallbackImporter{target: pkg, base: imp, targetHits: &targetHits}}).Check("example.com/synth/darwin_test", fs, []*ast.File{xf}, xinfo)
	if err != nil {
		t.Fatalf("type-check synth xtest: %v", err)
	}
	if targetHits == 0 {
		t.Fatal("memoryFallbackImporter fallback branch was not hit")
	}
	return newMainGuard(fs, xinfo, loadSymbols(pkg, xpkg), []*ast.File{xf}).run()
}

func TestMainThreadGuardCacheIncremental(t *testing.T) {
	small := loadExportMap(t, nil, []string{"testing"})
	if small["testing"] == "" {
		t.Fatal("missing testing export in small load")
	}
	larger := loadExportMap(t, nil, []string{"testing", "log"})
	if larger["log"] == "" {
		t.Fatalf("incremental cache missed log export (got %d entries)", len(larger))
	}
	delete(larger, "log")
	if again := loadExportMap(t, nil, []string{"log"}); again["log"] == "" {
		t.Fatal("caller mutation poisoned cached export map")
	}
}

func TestMainThreadGuardSynthetic(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
	}{
		{
			name: "AliasesDotImportShadowingAndLocalFns",
			files: map[string]string{
				"case_test.go": `package darwin
import rt "runtime"
import . "runtime"
import "testing"

type myT = testing.T
type myTB = testing.TB
type myApp = app

func shadow() {
	Goexit := func() {}
	mainFail := func() {}
	Goexit()
	mainFail()
}

type fakeApp struct{}
func (fakeApp) Post(func()) {}

func TestCases(t *testing.T, cond bool) {
	var mt *myT = t
	var tb myTB = t
	var ma *myApp = gui
	var fa fakeApp
	fn := func() { t.Fatal("local-fn") } // want: guarded tb-abort
	onMain(t, fn)

	// Reassigning a local function variable across branches keeps every target.
	var branchFn func()
	if cond {
		branchFn = func() { t.Fatal("branch-first-bad") } // want: guarded tb-abort
	} else {
		branchFn = func() { t.Error("branch-second-ok") }
	}
	onMain(t, branchFn)

	fatalVal := t.Fatal
	onMain(t, func() {
		shadow()
		fa.Post(func() { t.Fatal("not-app-post") })
		rt.Goexit() // want: guarded goexit
		Goexit() // want: guarded goexit
		mt.Fatal("a") // want: guarded tb-abort
		tb.Fatalf("b") // want: guarded tb-abort
		t.FailNow() // want: guarded tb-abort
		t.Skip("c") // want: guarded tb-abort
		t.Skipf("d") // want: guarded tb-abort
		t.SkipNow() // want: guarded tb-abort
		fatalVal("val") // want: guarded tb-abort
		(*testing.T).Fatalf(t, "expr") // want: guarded tb-abort
		t.Error("ok")
		t.Log("ok")
		mainFail("ok-in-guarded")
		mainFatalf("ok-in-guarded")
	})
	ma.Post(func() {
		t.Fatal("alias-app-post") // want: bare tb-abort
	})
}
`,
			},
		},
		{
			name: "CrossFileHelpersRecursionAndControlFlow",
			files: map[string]string{
				"a_test.go": `package darwin
import (
	"testing"
	"time"
)

func mustGoVal(t *testing.T) func() {
	t.Fatal("go-arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

func mustCleanupVal(t *testing.T) func() {
	t.Fatal("cleanup-arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

func mustPasteboardVal(t *testing.T) func() {
	t.Fatal("pasteboard-arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

func mustOnMainVal(t *testing.T) func() {
	t.Fatal("onmain-arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

func mustQueueVal(t *testing.T) func() {
	t.Fatal("queue-arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

func TestTopLevelIIFEAndChannelSend(t *testing.T) {
	func() {
		t.Fatal("toplevel-iife-outer-ok")
		onMain(t, func() { t.Fatal("toplevel-iife-bad") }) // want: guarded tb-abort
	}()
	defer func() {
		t.Fatal("toplevel-defer-outer-ok")
		onMain(t, func() { t.Fatal("toplevel-defer-bad") }) // want: guarded tb-abort
	}()
	ch := make(chan func(), 1)
	ch <- func() {
		t.Fatal("plain-chan-outer-ok")
		onMain(t, func() { t.Fatal("plain-chan-bad") }) // want: guarded tb-abort
	}
	nonGUIMainQueue <- func() {
		a := &app{}
		a.Post(func() { mainFail("bare-queue-nested-post") }) // want: bare mainfail
		a.drainPosted()
	}
}

func TestFlow(t *testing.T) {
	onMain(t, func() {
		stepOne(t)
		ping(t, false)
		ping(t, true)
		var rec func(bool)
		rec = func(fail bool) {
			if fail {
				t.Fatal("local-rec-bad") // want: guarded tb-abort
				return
			}
			rec(fail)
		}
		rec(false)
		defer func() { t.Fatal("defer-bad") }() // want: guarded tb-abort
		defer t.FailNow() // want: guarded tb-abort
		go func() { t.Fatal("go-ok") }()
		go func() { onMain(t, func() { t.Fatal("nested-in-go") }) }() // want: guarded tb-abort
		go mustGoVal(t)()
		go func(cb func()) { cb() }(func() { onMain(t, func() { t.Fatal("nested-in-go-arg") }) }) // want: guarded tb-abort
		bg := func() { onMain(t, func() { t.Fatal("nested-in-bg-local") }) } // want: guarded tb-abort
		go bg()
		t.Cleanup(func() { t.Fatal("cleanup-ok") })
		t.Cleanup(mustCleanupVal(t))
		time.AfterFunc(0, func() { t.Fatal("timer-ok") })
		_ = testing.AllocsPerRun(1, func() { t.Fatal("allocs-bad") }) // want: guarded tb-abort
		withPool(func() { t.Skip("pool-bad") }) // want: guarded tb-abort
		gui.readPasteboard(func() { t.FailNow() }) // want: guarded tb-abort
		gui.readPasteboard(mustPasteboardVal(t))
		onMain(t, mustOnMainVal(t))
		nonGUIMainQueue <- mustQueueVal(t)
		func() { gui.Post(func() { t.Fatal("nested-in-iife-bare") }) }() // want: bare tb-abort
		onAnyMain(t, func() {
			bg2 := func() { gui.Post(func() { mainFail("nested-in-main-lit") }) } // want: bare mainfail
			_ = bg2
		})
	})
}
`,
				"b_test.go": `package darwin
import "testing"

func stepOne(t *testing.T) { stepTwo(t) }
func stepTwo(t *testing.T) { t.Skipf("cross-file") } // want: guarded tb-abort

func ping(t *testing.T, fail bool) {
	if fail {
		t.Fatal("mutual-rec") // want: guarded tb-abort
		return
	}
	pong(t, fail)
}

func pong(t *testing.T, fail bool) {
	ping(t, fail)
}
`,
			},
		},
		{
			name: "EntryModesSyncPostAndIsolatedDead",
			files: map[string]string{
				"case_test.go": `package darwin
import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type enqMethodHelper struct{}
func (enqMethodHelper) send(w func()) { gui.Post(w) }

func routeMain(w func()) { gui.Post(w) }

func TestModes(t *testing.T, p platform.Platform) {
	var dead atomic.Bool
	var timeoutDead atomic.Bool
	dispatchMain(t, &dead, func(func()) {}, 0, false, "iso", func() {
		runtime.Goexit()
		t.Fatal("iso-ok")
	})
	dispatchMain(t, &timeoutDead, func(func()) {}, 0, false, "to", func() {
		t.Fatal("iso-to-ok")
	})
	dispatchMain(t, &dead, gui.Post, 0, false, "iso-gui", func() {
		runtime.Goexit() // want: guarded goexit
	})
	dispatchMain(t, &dead, func(w func()) { nonGUIMainQueue <- w }, 0, false, "iso-q", func() {
		t.Fatal("iso-q-bad") // want: guarded tb-abort
	})
	liveLocal := func(w func()) { gui.Post(w) }
	dispatchMain(t, &dead, liveLocal, 0, false, "iso-local-gui", func() {
		runtime.Goexit() // want: guarded goexit
	})
	liveMethodExpr := func(w func()) { (*app).Post(gui, w) }
	dispatchMain(t, &dead, liveMethodExpr, 0, false, "iso-me-gui", func() {
		t.Fatal("iso-me-gui-bad") // want: guarded tb-abort
	})
	livePlatform := func(w func()) { p.Post(w) }
	dispatchMain(t, &dead, livePlatform, 0, false, "iso-plat-post", func() {
		t.Fatal("iso-plat-post-bad") // want: guarded tb-abort
	})
	localApp := &app{}
	dispatchMain(t, &dead, func(w func()) { localApp.Post(w) }, 0, false, "iso-local-app", func() {
		runtime.Goexit()
	})
	guiAlias := gui
	dispatchMain(t, &dead, func(w func()) { guiAlias.Post(w) }, 0, false, "iso-gui-alias", func() {
		runtime.Goexit() // want: guarded goexit
	})
	var enq enqMethodHelper
	dispatchMain(t, &dead, enq.send, 0, false, "iso-method-helper", func() {
		t.Fatal("iso-method-helper-bad") // want: guarded tb-abort
	})
	dispatchMain(t, &dead, func(w func()) { routeMain(w) }, 0, false, "iso-route-helper", func() {
		t.Fatal("iso-route-helper-bad") // want: guarded tb-abort
	})
	send := func(w func()) { gui.Post(w) }
	dispatchMain(t, &dead, func(w func()) { send(w) }, 0, false, "iso-local-send", func() {
		t.Fatal("iso-local-send-bad") // want: guarded tb-abort
	})
	dispatchMain(t, &mainPumpDead, func(func()) {}, 0, false, "live", func() {
		mainFail("ok")
		t.Fatal("live-bad") // want: guarded tb-abort
	})

	gui.Post(func() {
		mainFail("bare-post-mf") // want: bare mainfail
		t.Fatal("bare-post-fatal") // want: bare tb-abort
	})
	(*app).Post(gui, func() {
		t.Fatal("method-expr-post") // want: bare tb-abort
	})
	p.Post(func() { mainFatalf("plat-post-mf") }) // want: bare mainfail
	gui.Run(func() { t.Fatal("run-fatal") }) // want: bare tb-abort
	p.Run(func() { mainFail("plat-run-mf") }) // want: bare mainfail
	whenMenuOpens(1, func() { t.Fatal("menu-fatal") }) // want: bare tb-abort
	nonGUIMainQueue <- func() { mainFail("queue-mf") } // want: bare mainfail

	a := &app{}
	a.Post(func() {
		a.Post(func() { t.Fatal("nested-sync-ok") })
		t.Fatal("sync-ok")
		mainFail("sync-mf-bad") // want: sync-post mainfail
		inner := &app{}
		inner.Post(func() {
			t.Fatal("inner-sync-ok")
			mainFail("inner-sync-mf-bad") // want: sync-post mainfail
		})
		inner.drainPosted()
	})
	a.drainPostedBatch(func() {})

	b := &app{}
	b.Post(func() { t.Fatal("sync-drained-ok") })
	b.drainPosted()

	c := &app{}
	c.Post(func() { t.Fatal("sync-appq-ok") })
	drainAppQueue(c)

	alias := gui
	alias.Post(func() { t.Fatal("alias-gui-bad") }) // want: bare tb-abort
	alias.drainPosted()
	t.Run("gui-alias-sub", func(t *testing.T) {
		alias.Post(func() { t.Fatal("sub-alias-gui-bad") }) // want: bare tb-abort
		onMain(t, func() {})
		alias.drainPosted()
	})
	func() {
		alias.Post(func() { t.Fatal("iife-alias-gui-bad") }) // want: bare tb-abort
		alias.drainPosted()
	}()

	var varAlias = gui
	varAlias.Post(func() { t.Fatal("var-alias-gui-bad") }) // want: bare tb-abort
	varAlias.drainPosted()

	// Function parameter app vars are excluded from sync-post exemption.
	checkParamApp := func(paramApp *app) {
		paramApp.Post(func() { t.Fatal("param-app-bad") }) // want: bare tb-abort
		paramApp.drainPosted()
	}
	_ = checkParamApp

	undrained := &app{}
	undrained.Post(func() { t.Fatal("undrained-bad") }) // want: bare tb-abort

	onMain(t, func() {
		local := &app{}
		local.Post(func() { t.Fatal("in-main-bad") }) // want: bare tb-abort
		local.drainPosted()
	})

	mainDrained := &app{}
	mainDrained.Post(func() { t.Fatal("drained-on-main-bad") }) // want: bare tb-abort
	onMain(t, func() { mainDrained.drainPosted() })

	crossSub := &app{}
	t.Run("post", func(t *testing.T) {
		crossSub.Post(func() { t.Fatal("cross-sub-bad") }) // want: bare tb-abort
	})
	t.Run("drain", func(t *testing.T) { crossSub.drainPosted() })

	t.Run("self", func(t *testing.T) {
		self := &app{}
		self.Post(func() {
			t.Fatal("self-sync-ok")
			mainFail("self-sync-mf-bad") // want: sync-post mainfail
		})
		self.drainPosted()
	})
}
`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertAnnotatedViolations(t, tc.files, checkSynthetic(t, tc.files))
		})
	}

	t.Run("XTestExternalPackage", func(t *testing.T) {
		files := map[string]string{
			"ext_test.go": `package darwin_test
import (
	"testing"
	"github.com/linuxsong/ambi/internal/platform"
	"example.com/synth/darwin"
)

func TestExt(t *testing.T, p platform.Platform) {
	p.Post(func() { t.Fatal("xtest-bare-post") }) // want: bare tb-abort
	darwin.ExportedGUI.Post(func() { t.Fatal("xtest-exported-post") }) // want: bare tb-abort
}
`,
		}
		assertAnnotatedViolations(t, files, checkSyntheticWithXTest(t, files["ext_test.go"]))
	})
}
