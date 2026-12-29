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
	"slices"
	"sort"
	"strings"
	"testing"
)

const (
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
	view    buildView
	bp      *build.Package
	fs      *token.FileSet
	pkg     *types.Package
	files   []*ast.File
	info    *types.Info
	xpkg    *types.Package
	xfiles  []*ast.File
	xinfo   *types.Info
	exports map[string]string
}

var cachedExportMaps = map[string]map[string]string{}

type memoryFallbackImporter struct {
	target *types.Package
	base   types.Importer
}

func (m memoryFallbackImporter) Import(path string) (*types.Package, error) {
	if m.target != nil && path == m.target.Path() {
		return m.target, nil
	}
	return m.base.Import(path)
}

func TestMainThreadGuard(t *testing.T) {
	loaded := make([]*loadedPackage, 0, len(guardViews))
	for _, view := range guardViews {
		lp := loadDarwinView(t, view)
		loaded = append(loaded, lp)
	}
	assertAllTestFilesCovered(t, loaded)

	for _, lp := range loaded {
		t.Run("RealPackage/"+lp.view.name, func(t *testing.T) {
			violations := analyzeLoadedPackage(lp)
			for _, v := range violations {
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

	deps := collectViewDeps(bp)
	exports := loadExportMap(t, view.tags, deps)
	fs := token.NewFileSet()

	inPkgNames := make([]string, 0, len(bp.GoFiles)+len(bp.TestGoFiles))
	inPkgNames = append(inPkgNames, bp.GoFiles...)
	inPkgNames = append(inPkgNames, bp.TestGoFiles...)
	files := parseFileList(t, fs, inPkgNames)

	imp := importer.ForCompiler(fs, "gc", exportOpener(exports))
	info := newTypesInfo()
	pkg, err := (&types.Config{Importer: imp}).Check(bp.ImportPath, fs, files, info)
	if err != nil {
		t.Fatalf("type-check %s view: %v", view.name, err)
	}

	lp := &loadedPackage{
		view:    view,
		bp:      bp,
		fs:      fs,
		pkg:     pkg,
		files:   files,
		info:    info,
		exports: exports,
	}

	if len(bp.XTestGoFiles) > 0 {
		xfiles := parseFileList(t, fs, bp.XTestGoFiles)
		xinfo := newTypesInfo()
		ximp := memoryFallbackImporter{target: pkg, base: imp}
		xpkg, xerr := (&types.Config{Importer: ximp}).Check(bp.ImportPath+"_test", fs, xfiles, xinfo)
		if xerr != nil {
			t.Fatalf("type-check %s xtest view: %v", view.name, xerr)
		}
		lp.xpkg = xpkg
		lp.xfiles = xfiles
		lp.xinfo = xinfo
	}

	return lp
}

func collectViewDeps(bp *build.Package) []string {
	set := map[string]struct{}{}
	add := func(list []string) {
		for _, imp := range list {
			if imp == "unsafe" || imp == "C" || imp == bp.ImportPath {
				continue
			}
			set[imp] = struct{}{}
		}
	}
	add(bp.Imports)
	add(bp.TestImports)
	add(bp.XTestImports)
	deps := slices.Collect(maps.Keys(set))
	sort.Strings(deps)
	return deps
}

func loadExportMap(t *testing.T, tags, deps []string) map[string]string {
	t.Helper()
	key := strings.Join(tags, ",")
	if cached, ok := cachedExportMaps[key]; ok {
		return cached
	}
	if len(deps) == 0 {
		empty := map[string]string{}
		cachedExportMaps[key] = empty
		return empty
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go command unavailable: %v", err)
	}

	args := []string{"list", "-export", "-deps"}
	if len(tags) > 0 {
		args = append(args, "-tags="+strings.Join(tags, ","))
	}
	args = append(args, "-f", "{{.ImportPath}}={{.Export}}", "--")
	args = append(args, deps...)

	out, err := exec.Command("go", args...).Output()
	if err != nil {
		stderr := ""
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			stderr = string(exitErr.Stderr)
		}
		t.Fatalf("go list exports (%s): %v\n%s", key, err, stderr)
	}

	exports := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		impPath, exportPath, ok := strings.Cut(sc.Text(), "=")
		if ok && impPath != "" && exportPath != "" {
			exports[impPath] = exportPath
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan go list output: %v", err)
	}
	cachedExportMaps[key] = exports
	return exports
}

func exportOpener(exports map[string]string) func(string) (io.ReadCloser, error) {
	return func(path string) (io.ReadCloser, error) {
		p := exports[path]
		if p == "" {
			return nil, fmt.Errorf("missing export data for %q", path)
		}
		return os.Open(p)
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
		Types:      map[ast.Expr]types.TypeAndValue{},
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
		if entry.IsDir() || !strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		if !covered[name] {
			t.Errorf("test file %s is not covered by any checked build-tag view", name)
		}
	}
}

func analyzeLoadedPackage(lp *loadedPackage) []violation {
	syms := loadSymbols(lp.pkg, lp.pkg)
	a := newGuardAnalyzer(lp.fs, lp.info, syms, lp.files)
	violations := a.run()

	if len(lp.xfiles) > 0 && lp.xpkg != nil {
		xsyms := loadSymbols(lp.pkg, lp.xpkg)
		xa := newGuardAnalyzer(lp.fs, lp.xinfo, xsyms, lp.xfiles)
		violations = append(violations, xa.run()...)
	}
	return violations
}

type guardSymbols struct {
	pkg                  *types.Package
	testingTB            *types.Interface
	platformIface        *types.Interface
	appType              *types.Named
	postMethod           *types.Func
	runMethod            *types.Func
	readPasteboardMethod *types.Func
	drainPostedMethod    *types.Func
	drainPostedBatchFn   *types.Func
	mainFailFn           *types.Func
	mainFatalfFn         *types.Func
	onMainFn             *types.Func
	onAnyMainFn          *types.Func
	dispatchMainFn       *types.Func
	whenMenuOpensFn      *types.Func
	withPoolFn           *types.Func
	drainAppQueueFn      *types.Func
	guiVar               *types.Var
	nonGUIMainQueueVar   *types.Var
	mainPumpDeadVar      *types.Var
}

func loadSymbols(targetPkg, importRoot *types.Package) guardSymbols {
	syms := guardSymbols{pkg: targetPkg}
	if testingPkg := findImportedPkg(importRoot, "testing"); testingPkg != nil {
		if obj := testingPkg.Scope().Lookup("TB"); obj != nil {
			syms.testingTB, _ = obj.Type().Underlying().(*types.Interface)
		}
	}
	if platPkg := findImportedPkg(importRoot, darwinPlatformImportPath); platPkg != nil {
		if obj := platPkg.Scope().Lookup("Platform"); obj != nil {
			syms.platformIface, _ = obj.Type().Underlying().(*types.Interface)
		}
	}

	scope := targetPkg.Scope()
	syms.mainFailFn, _ = scope.Lookup("mainFail").(*types.Func)
	syms.mainFatalfFn, _ = scope.Lookup("mainFatalf").(*types.Func)
	syms.onMainFn, _ = scope.Lookup("onMain").(*types.Func)
	syms.onAnyMainFn, _ = scope.Lookup("onAnyMain").(*types.Func)
	syms.dispatchMainFn, _ = scope.Lookup("dispatchMain").(*types.Func)
	syms.whenMenuOpensFn, _ = scope.Lookup("whenMenuOpens").(*types.Func)
	syms.withPoolFn, _ = scope.Lookup("withPool").(*types.Func)
	syms.drainAppQueueFn, _ = scope.Lookup("drainAppQueue").(*types.Func)
	syms.guiVar, _ = scope.Lookup("gui").(*types.Var)
	syms.nonGUIMainQueueVar, _ = scope.Lookup("nonGUIMainQueue").(*types.Var)
	syms.mainPumpDeadVar, _ = scope.Lookup("mainPumpDead").(*types.Var)

	if appObj, ok := scope.Lookup("app").(*types.TypeName); ok {
		if named, ok := appObj.Type().(*types.Named); ok {
			syms.appType = named
			ptr := types.NewPointer(named)
			syms.postMethod = lookupMethod(ptr, targetPkg, "Post")
			syms.runMethod = lookupMethod(ptr, targetPkg, "Run")
			syms.readPasteboardMethod = lookupMethod(ptr, targetPkg, "readPasteboard")
			syms.drainPostedMethod = lookupMethod(ptr, targetPkg, "drainPosted")
			syms.drainPostedBatchFn = lookupMethod(ptr, targetPkg, "drainPostedBatch")
		}
	}
	return syms
}

func findImportedPkg(root *types.Package, targetPath string) *types.Package {
	if root == nil {
		return nil
	}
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

type targetKind uint8

const (
	targetDecl targetKind = iota
	targetLit
	targetFunc
	targetVar
	targetForbidden
)

type funcTarget struct {
	kind   targetKind
	fn     *types.Func
	decl   *ast.FuncDecl
	lit    *ast.FuncLit
	obj    types.Object
	forbid forbiddenKind
	name   string
	recv   ast.Expr
}

func (ft funcTarget) id() string {
	switch ft.kind {
	case targetDecl:
		return fmt.Sprintf("D:%p", ft.decl)
	case targetLit:
		return fmt.Sprintf("L:%p", ft.lit)
	case targetFunc:
		return fmt.Sprintf("F:%p", ft.fn)
	case targetVar:
		return fmt.Sprintf("V:%p", ft.obj)
	case targetForbidden:
		return fmt.Sprintf("X:%d:%s", ft.forbid, ft.name)
	default:
		return "?"
	}
}

type violation struct {
	pos  token.Position
	mode entryMode
	name string
	kind forbiddenKind
	via  []string
}

type violationKey struct {
	filename string
	line     int
	col      int
	mode     entryMode
	kind     forbiddenKind
}

func (v violation) key() violationKey {
	return violationKey{
		filename: v.pos.Filename,
		line:     v.pos.Line,
		col:      v.pos.Column,
		mode:     v.mode,
		kind:     v.kind,
	}
}

func (v violation) format() string {
	chain := ""
	if len(v.via) > 0 {
		chain = " (via " + strings.Join(v.via, " -> ") + ")"
	}
	return fmt.Sprintf("%s: forbidden %s call inside %s main-thread context%s", v.pos, v.name, v.mode, chain)
}

type entryMatch struct {
	mode       entryMode
	fnArgIdx   int
	deadArgIdx int
	recvExpr   ast.Expr
	isPost     bool
}

type walkCtx struct {
	mode          entryMode
	enclosingDecl *ast.FuncDecl
	paramFuncs    map[*types.Var][]funcTarget
	paramTypes    map[*types.Var][]types.Type
	chain         []string
}

type activeKey struct {
	mode entryMode
	node ast.Node
}

type visitKey struct {
	mode   entryMode
	node   ast.Node
	envKey string
}

type guardAnalyzer struct {
	fs             *token.FileSet
	info           *types.Info
	syms           guardSymbols
	files          []*ast.File
	funcDecls      map[*types.Func]*ast.FuncDecl
	namedTypes     []types.Type
	varFuncs       map[types.Object][]funcTarget
	varTypes       map[types.Object][]types.Type
	varTypeAliases map[types.Object][]types.Object
	ifaceImpls     map[*types.Interface][]types.Type
	mayAliasGUI    map[types.Object]bool
	syncDrained    map[*ast.FuncDecl]map[types.Object]bool
	active         map[activeKey]bool
	visited        map[visitKey]bool
	seenViols      map[violationKey]bool
	violations     []violation
}

func newGuardAnalyzer(fs *token.FileSet, info *types.Info, syms guardSymbols, files []*ast.File) *guardAnalyzer {
	return &guardAnalyzer{
		fs:             fs,
		info:           info,
		syms:           syms,
		files:          files,
		funcDecls:      map[*types.Func]*ast.FuncDecl{},
		varFuncs:       map[types.Object][]funcTarget{},
		varTypes:       map[types.Object][]types.Type{},
		varTypeAliases: map[types.Object][]types.Object{},
		ifaceImpls:     map[*types.Interface][]types.Type{},
		mayAliasGUI:    map[types.Object]bool{},
		syncDrained:    map[*ast.FuncDecl]map[types.Object]bool{},
		active:         map[activeKey]bool{},
		visited:        map[visitKey]bool{},
		seenViols:      map[violationKey]bool{},
	}
}

func (a *guardAnalyzer) run() []violation {
	a.buildIndex()
	for _, f := range a.files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			a.scanEntries(fn.Body, fn, false)
		}
	}
	sort.Slice(a.violations, func(i, j int) bool {
		pi, pj := a.violations[i].pos, a.violations[j].pos
		if pi.Filename != pj.Filename {
			return pi.Filename < pj.Filename
		}
		if pi.Line != pj.Line {
			return pi.Line < pj.Line
		}
		if pi.Column != pj.Column {
			return pi.Column < pj.Column
		}
		return a.violations[i].mode < a.violations[j].mode
	})
	return a.violations
}

func (a *guardAnalyzer) buildIndex() {
	if a.syms.guiVar != nil {
		a.mayAliasGUI[a.syms.guiVar] = true
	}
	for _, f := range a.files {
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				if obj, ok := a.info.Defs[d.Name].(*types.Func); ok {
					a.funcDecls[obj] = d
				}
			case *ast.GenDecl:
				a.indexNamedTypes(d)
			}
		}
	}
	for _, f := range a.files {
		a.indexBindingsInNode(f)
	}
	a.propagateGUIAliases()
	for _, f := range a.files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			a.collectSyncDrained(fn.Body, fn)
		}
	}
}

func (a *guardAnalyzer) indexNamedTypes(gd *ast.GenDecl) {
	if gd.Tok != token.TYPE {
		return
	}
	for _, spec := range gd.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Assign.IsValid() {
			continue
		}
		obj, ok := a.info.Defs[ts.Name].(*types.TypeName)
		if !ok {
			continue
		}
		typ := obj.Type()
		if _, isIface := typ.Underlying().(*types.Interface); isIface {
			continue
		}
		a.namedTypes = append(a.namedTypes, typ, types.NewPointer(typ))
	}
}

func (a *guardAnalyzer) indexBindingsInNode(root ast.Node) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			a.indexValueSpec(x)
		case *ast.AssignStmt:
			a.indexAssignStmt(x)
		case *ast.CompositeLit:
			a.indexCompositeLit(x)
		case *ast.CallExpr:
			a.indexCallTypeArgs(x)
		}
		return true
	})
}

func (a *guardAnalyzer) indexValueSpec(spec *ast.ValueSpec) {
	for i, name := range spec.Names {
		if i >= len(spec.Values) {
			return
		}
		obj := a.info.Defs[name]
		if obj == nil {
			continue
		}
		a.recordBinding(obj, spec.Values[i])
	}
}

func (a *guardAnalyzer) indexAssignStmt(stmt *ast.AssignStmt) {
	if stmt.Tok != token.ASSIGN && stmt.Tok != token.DEFINE {
		return
	}
	if len(stmt.Lhs) != len(stmt.Rhs) {
		return
	}
	for i, lhs := range stmt.Lhs {
		obj := a.lhsObject(lhs)
		if obj == nil {
			continue
		}
		a.recordBinding(obj, stmt.Rhs[i])
	}
}

func (a *guardAnalyzer) indexCompositeLit(lit *ast.CompositeLit) {
	tv, ok := a.info.Types[lit]
	if !ok || tv.Type == nil {
		return
	}
	st, ok := tv.Type.Underlying().(*types.Struct)
	if !ok {
		return
	}
	for i, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			keyIdent, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			if obj := a.info.Uses[keyIdent]; obj != nil {
				a.recordBinding(obj, kv.Value)
			}
			continue
		}
		if i < st.NumFields() {
			a.recordBinding(st.Field(i), el)
		}
	}
}

func (a *guardAnalyzer) indexCallTypeArgs(call *ast.CallExpr) {
	fn := a.directCalleeFunc(call.Fun)
	if fn == nil {
		return
	}
	decl := a.funcDecls[fn]
	if decl == nil || decl.Type.Params == nil {
		return
	}
	params := a.funcParamVars(decl)
	argIdx := 0
	if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
		if infoSel := a.info.Selections[sel]; infoSel != nil && infoSel.Kind() == types.MethodExpr {
			argIdx = 1
		}
	}
	for i, p := range params {
		idx := i + argIdx
		if idx >= len(call.Args) {
			return
		}
		if typ := a.concreteTypeOfExpr(call.Args[idx]); typ != nil {
			if _, isIface := p.Type().Underlying().(*types.Interface); isIface {
				a.addVarType(p, typ)
			}
		}
	}
}

func (a *guardAnalyzer) recordBinding(obj types.Object, expr ast.Expr) {
	if obj == nil || expr == nil {
		return
	}
	if src := a.identObject(unwrapParens(expr)); src != nil {
		if _, isVar := src.(*types.Var); isVar {
			a.addVarFunc(obj, funcTarget{kind: targetVar, obj: src})
			a.addVarTypeAlias(obj, src)
		} else {
			for _, ft := range a.directExprTargets(expr) {
				a.addVarFunc(obj, ft)
			}
		}
	} else {
		for _, ft := range a.directExprTargets(expr) {
			a.addVarFunc(obj, ft)
		}
	}
	if typ := a.concreteTypeOfExpr(expr); typ != nil {
		a.addVarType(obj, typ)
	}
}

func (a *guardAnalyzer) addVarTypeAlias(obj, src types.Object) {
	if obj == src || slices.Contains(a.varTypeAliases[obj], src) {
		return
	}
	a.varTypeAliases[obj] = append(a.varTypeAliases[obj], src)
}

func (a *guardAnalyzer) addVarFunc(obj types.Object, ft funcTarget) {
	id := ft.id()
	for _, existing := range a.varFuncs[obj] {
		if existing.id() == id {
			return
		}
	}
	a.varFuncs[obj] = append(a.varFuncs[obj], ft)
}

func (a *guardAnalyzer) addVarType(obj types.Object, typ types.Type) {
	for _, existing := range a.varTypes[obj] {
		if types.Identical(existing, typ) {
			return
		}
	}
	a.varTypes[obj] = append(a.varTypes[obj], typ)
}

func (a *guardAnalyzer) propagateGUIAliases() {
	if a.syms.guiVar == nil {
		return
	}
	mark := func(obj types.Object, expr ast.Expr) bool {
		if obj == nil || a.mayAliasGUI[obj] {
			return false
		}
		src := a.identObject(unwrapParens(expr))
		if src == nil || !a.mayAliasGUI[src] {
			return false
		}
		a.mayAliasGUI[obj] = true
		return true
	}
	for changed := true; changed; {
		changed = false
		for _, f := range a.files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.ValueSpec:
					for i, name := range x.Names {
						if i < len(x.Values) && mark(a.info.Defs[name], x.Values[i]) {
							changed = true
						}
					}
				case *ast.AssignStmt:
					if (x.Tok == token.ASSIGN || x.Tok == token.DEFINE) && len(x.Lhs) == len(x.Rhs) {
						for i, lhs := range x.Lhs {
							if mark(a.lhsObject(lhs), x.Rhs[i]) {
								changed = true
							}
						}
					}
				case *ast.CallExpr:
					if a.propagateGUICallArgs(x) {
						changed = true
					}
				}
				return true
			})
		}
	}
}

func (a *guardAnalyzer) propagateGUICallArgs(call *ast.CallExpr) bool {
	fn := a.directCalleeFunc(call.Fun)
	decl := a.funcDecls[fn]
	if decl == nil || decl.Type.Params == nil {
		return false
	}
	params := a.funcParamVars(decl)
	argIdx := 0
	if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
		if infoSel := a.info.Selections[sel]; infoSel != nil && infoSel.Kind() == types.MethodExpr {
			argIdx = 1
		}
	}
	changed := false
	for i, p := range params {
		idx := i + argIdx
		if idx >= len(call.Args) || a.mayAliasGUI[p] {
			continue
		}
		src := a.identObject(unwrapParens(call.Args[idx]))
		if src != nil && a.mayAliasGUI[src] {
			a.mayAliasGUI[p] = true
			changed = true
		}
	}
	return changed
}

func (a *guardAnalyzer) collectSyncDrained(node ast.Node, enclosing *ast.FuncDecl) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.GoStmt:
			return false
		case *ast.SendStmt:
			if a.isNonGUIMainQueueSend(x) {
				return false
			}
		case *ast.CallExpr:
			if a.isDetachedCallbackCall(x) {
				return false
			}
			if _, ok := a.resolveEntryCall(x, walkCtx{}); ok {
				return false
			}
			a.recordSyncDrainCall(x, enclosing)
		}
		return true
	})
}

func (a *guardAnalyzer) recordSyncDrainCall(call *ast.CallExpr, enclosing *ast.FuncDecl) {
	fn := a.directCalleeFunc(call.Fun)
	if fn == nil {
		return
	}
	var recvObj types.Object
	switch {
	case fn == a.syms.drainPostedBatchFn || fn == a.syms.drainPostedMethod:
		if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
			if infoSel := a.info.Selections[sel]; infoSel != nil {
				if infoSel.Kind() == types.MethodExpr && len(call.Args) > 0 {
					recvObj = a.identObject(unwrapParens(call.Args[0]))
				} else {
					recvObj = a.identObject(unwrapParens(sel.X))
				}
			}
		}
	case fn == a.syms.drainAppQueueFn && len(call.Args) > 0:
		recvObj = a.identObject(unwrapParens(call.Args[0]))
	}
	if recvObj == nil {
		return
	}
	if a.syncDrained[enclosing] == nil {
		a.syncDrained[enclosing] = map[types.Object]bool{}
	}
	a.syncDrained[enclosing][recvObj] = true
}

func (a *guardAnalyzer) scanEntries(node ast.Node, enclosing *ast.FuncDecl, inMain bool) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.GoStmt:
			a.scanEntries(x.Call.Fun, enclosing, false)
			for _, arg := range x.Call.Args {
				a.scanEntries(arg, enclosing, false)
			}
			return false
		case *ast.SendStmt:
			if a.isNonGUIMainQueueSend(x) {
				ctx := walkCtx{mode: modeBare, enclosingDecl: enclosing, chain: []string{"nonGUIMainQueue"}}
				a.invokeExpr(x.Value, ctx)
				a.scanEntries(x.Value, enclosing, true)
				return false
			}
		case *ast.CallExpr:
			if detachedIdx, ok := a.detachedCallbackArgIndex(x); ok {
				a.scanEntries(x.Fun, enclosing, inMain)
				for i, arg := range x.Args {
					a.scanEntries(arg, enclosing, inMain && i != detachedIdx)
				}
				return false
			}
			if match, ok := a.resolveEntryCall(x, walkCtx{}); ok {
				a.handleEntryCall(x, match, enclosing, inMain)
				return false
			}
		}
		return true
	})
}

func (a *guardAnalyzer) handleEntryCall(call *ast.CallExpr, match entryMatch, enclosing *ast.FuncDecl, inMain bool) {
	a.scanEntries(call.Fun, enclosing, inMain)
	for i, arg := range call.Args {
		if i == match.fnArgIdx {
			continue
		}
		a.scanEntries(arg, enclosing, inMain)
	}
	if match.fnArgIdx >= len(call.Args) {
		return
	}
	fnArg := call.Args[match.fnArgIdx]
	if match.deadArgIdx >= 0 && match.deadArgIdx < len(call.Args) && a.isLocalIsolatedDead(call.Args[match.deadArgIdx]) {
		a.scanEntries(fnArg, enclosing, false)
		return
	}

	mode := match.mode
	if match.isPost && !inMain && a.isSyncPostEligible(match.recvExpr, enclosing) {
		mode = modeSyncPost
	}
	ctx := walkCtx{
		mode:          mode,
		enclosingDecl: enclosing,
		chain:         []string{a.entryLabel(call, match)},
	}
	a.invokeExpr(fnArg, ctx)
	a.scanEntries(fnArg, enclosing, inMain || mode.inMain())
}

func (a *guardAnalyzer) entryLabel(call *ast.CallExpr, match entryMatch) string {
	if match.isPost {
		return "Post"
	}
	switch x := unwrapParens(call.Fun).(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	default:
		return match.mode.String()
	}
}

func (a *guardAnalyzer) isSyncPostEligible(recv ast.Expr, enclosing *ast.FuncDecl) bool {
	if recv == nil || enclosing == nil {
		return false
	}
	obj := a.identObject(unwrapParens(recv))
	if obj == nil || obj == a.syms.guiVar || a.mayAliasGUI[obj] {
		return false
	}
	return a.syncDrained[enclosing][obj]
}

func (a *guardAnalyzer) isLocalIsolatedDead(expr ast.Expr) bool {
	u, ok := unwrapParens(expr).(*ast.UnaryExpr)
	if !ok || u.Op != token.AND {
		return false
	}
	id, ok := unwrapParens(u.X).(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := a.info.Uses[id].(*types.Var)
	if !ok || v == a.syms.mainPumpDeadVar || v.Parent() == nil || v.Parent() == a.syms.pkg.Scope() {
		return false
	}
	named, ok := types.Unalias(v.Type()).(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == "sync/atomic" && named.Obj().Name() == "Bool"
}

func (a *guardAnalyzer) walkNode(node ast.Node, ctx walkCtx) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.GoStmt:
			a.walkCallArgsOnly(x.Call, ctx)
			return false
		case *ast.DeferStmt:
			a.walkCall(x.Call, ctx)
			return false
		case *ast.SendStmt:
			a.walkNode(x.Chan, ctx)
			a.walkNode(x.Value, ctx)
			if a.isNonGUIMainQueueSend(x) {
				next := ctx
				next.mode = modeBare
				next.chain = appendChain(ctx.chain, "nonGUIMainQueue")
				a.invokeExpr(x.Value, next)
			}
			return false
		case *ast.CallExpr:
			a.walkCall(x, ctx)
			return false
		}
		return true
	})
}

func (a *guardAnalyzer) walkCallArgsOnly(call *ast.CallExpr, ctx walkCtx) {
	a.walkNode(call.Fun, ctx)
	for _, arg := range call.Args {
		a.walkNode(arg, ctx)
	}
}

func (a *guardAnalyzer) walkCall(call *ast.CallExpr, ctx walkCtx) {
	if detachedIdx, ok := a.detachedCallbackArgIndex(call); ok {
		a.walkNode(call.Fun, ctx)
		for i, arg := range call.Args {
			if i == detachedIdx {
				// Skip invoking detached callback; only evaluate call expressions that produce it.
				if _, isLit := unwrapParens(arg).(*ast.FuncLit); !isLit {
					a.walkNode(arg, ctx)
				}
				continue
			}
			a.walkNode(arg, ctx)
		}
		return
	}

	if passthroughIdx, ok := a.passthroughCallbackArgIndex(call); ok {
		a.walkNode(call.Fun, ctx)
		for i, arg := range call.Args {
			if i == passthroughIdx {
				a.invokeExpr(arg, ctx)
				continue
			}
			a.walkNode(arg, ctx)
		}
		return
	}

	if match, ok := a.resolveEntryCall(call, ctx); ok {
		a.walkNode(call.Fun, ctx)
		for i, arg := range call.Args {
			if i == match.fnArgIdx {
				continue
			}
			a.walkNode(arg, ctx)
		}
		if match.fnArgIdx < len(call.Args) {
			if match.deadArgIdx >= 0 && match.deadArgIdx < len(call.Args) && a.isLocalIsolatedDead(call.Args[match.deadArgIdx]) {
				return
			}
			mode := match.mode
			if match.isPost && !ctx.mode.inMain() && a.isSyncPostEligible(match.recvExpr, ctx.enclosingDecl) {
				mode = modeSyncPost
			}
			next := walkCtx{
				mode:          mode,
				enclosingDecl: ctx.enclosingDecl,
				paramFuncs:    ctx.paramFuncs,
				paramTypes:    ctx.paramTypes,
				chain:         appendChain(ctx.chain, a.entryLabel(call, match)),
			}
			a.invokeExpr(call.Args[match.fnArgIdx], next)
		}
		return
	}

	a.walkCallArgsOnly(call, ctx)
	a.invokeCall(call, ctx)
}

func (a *guardAnalyzer) invokeCall(call *ast.CallExpr, ctx walkCtx) {
	targets := a.resolveExprTargets(call.Fun, ctx)
	if len(targets) == 0 {
		return
	}
	argOffset := 0
	if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
		if infoSel := a.info.Selections[sel]; infoSel != nil && infoSel.Kind() == types.MethodExpr {
			argOffset = 1
		}
	}
	for _, tgt := range targets {
		a.invokeTarget(tgt, call.Pos(), call.Args, argOffset, ctx)
	}
}

func (a *guardAnalyzer) invokeExpr(expr ast.Expr, ctx walkCtx) {
	if expr == nil {
		return
	}
	// Evaluate value-producing expressions before checking targets if it's a call result.
	if call, ok := unwrapParens(expr).(*ast.CallExpr); ok {
		a.walkCall(call, ctx)
	}
	for _, tgt := range a.resolveExprTargets(expr, ctx) {
		a.invokeTarget(tgt, expr.Pos(), nil, 0, ctx)
	}
}

func (a *guardAnalyzer) invokeTarget(tgt funcTarget, pos token.Pos, args []ast.Expr, argOffset int, ctx walkCtx) {
	switch tgt.kind {
	case targetForbidden:
		if ctx.mode.forbids(tgt.forbid) {
			a.recordViolation(pos, ctx.mode, tgt.name, tgt.forbid, ctx.chain)
		}
	case targetDecl:
		if tgt.decl == nil || tgt.decl.Body == nil {
			return
		}
		next := a.bindCallCtx(tgt.decl.Type.Params, args, argOffset, ctx, tgt.decl.Name.Name)
		a.enterBody(tgt.decl, tgt.decl.Body, next)
	case targetLit:
		if tgt.lit == nil || tgt.lit.Body == nil {
			return
		}
		next := a.bindCallCtx(tgt.lit.Type.Params, args, argOffset, ctx, "")
		a.enterBody(tgt.lit, tgt.lit.Body, next)
	case targetFunc:
		if kind, name := a.classifyForbiddenFunc(tgt.fn, nil); kind != forbidNone {
			if ctx.mode.forbids(kind) {
				a.recordViolation(pos, ctx.mode, name, kind, ctx.chain)
			}
		}
	}
}

func (a *guardAnalyzer) enterBody(keyNode ast.Node, body *ast.BlockStmt, ctx walkCtx) {
	act := activeKey{mode: ctx.mode, node: keyNode}
	if a.active[act] {
		return
	}
	vk := visitKey{mode: ctx.mode, node: keyNode, envKey: ctx.envKey()}
	if a.visited[vk] {
		return
	}
	a.visited[vk] = true
	a.active[act] = true
	a.walkNode(body, ctx)
	delete(a.active, act)
}

func (ctx walkCtx) envKey() string {
	if len(ctx.paramFuncs) == 0 && len(ctx.paramTypes) == 0 {
		return ""
	}
	var parts []string
	for v, fts := range ctx.paramFuncs {
		var ids []string
		for _, ft := range fts {
			ids = append(ids, ft.id())
		}
		sort.Strings(ids)
		parts = append(parts, fmt.Sprintf("f:%p=[%s]", v, strings.Join(ids, ",")))
	}
	for v, typs := range ctx.paramTypes {
		var names []string
		for _, typ := range typs {
			names = append(names, typ.String())
		}
		sort.Strings(names)
		parts = append(parts, fmt.Sprintf("t:%p=[%s]", v, strings.Join(names, ",")))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func (a *guardAnalyzer) bindCallCtx(fieldList *ast.FieldList, args []ast.Expr, argOffset int, ctx walkCtx, label string) walkCtx {
	next := walkCtx{
		mode:          ctx.mode,
		enclosingDecl: ctx.enclosingDecl,
		chain:         ctx.chain,
	}
	if label != "" {
		next.chain = appendChain(ctx.chain, label)
	}
	if fieldList == nil || len(args) <= argOffset {
		return next
	}
	var params []*types.Var
	for _, field := range fieldList.List {
		for _, name := range field.Names {
			if v, ok := a.info.Defs[name].(*types.Var); ok {
				params = append(params, v)
			}
		}
	}
	for i, p := range params {
		idx := i + argOffset
		if idx >= len(args) {
			break
		}
		if fts := a.resolveExprTargets(args[idx], ctx); len(fts) > 0 {
			if next.paramFuncs == nil {
				next.paramFuncs = map[*types.Var][]funcTarget{}
			}
			next.paramFuncs[p] = fts
		}
		if typs := a.resolveExprConcreteTypes(args[idx], ctx); len(typs) > 0 {
			if next.paramTypes == nil {
				next.paramTypes = map[*types.Var][]types.Type{}
			}
			next.paramTypes[p] = typs
		}
	}
	return next
}

func (a *guardAnalyzer) recordViolation(pos token.Pos, mode entryMode, name string, kind forbiddenKind, chain []string) {
	v := violation{
		pos:  a.fs.Position(pos),
		mode: mode,
		name: name,
		kind: kind,
		via:  slices.Clone(chain),
	}
	k := v.key()
	if a.seenViols[k] {
		return
	}
	a.seenViols[k] = true
	a.violations = append(a.violations, v)
}

func (a *guardAnalyzer) resolveEntryCall(call *ast.CallExpr, ctx walkCtx) (entryMatch, bool) {
	fun := unwrapParens(call.Fun)
	if match, ok := a.matchDirectEntry(fun); ok {
		return match, true
	}
	// Support function-value / method-value indirection (e.g. post := gui.Post; post(fn)).
	for _, tgt := range a.resolveExprTargets(fun, ctx) {
		if match, ok := a.matchEntryFunc(tgt.fn, tgt.recv, false); ok {
			return match, true
		}
	}
	return entryMatch{}, false
}

func (a *guardAnalyzer) matchDirectEntry(fun ast.Expr) (entryMatch, bool) {
	switch x := fun.(type) {
	case *ast.Ident:
		fn, _ := a.info.Uses[x].(*types.Func)
		return a.matchEntryFunc(fn, nil, false)
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			isMethodExpr := sel.Kind() == types.MethodExpr
			recv := x.X
			if isMethodExpr {
				recv = nil
			}
			if a.isPlatformMethod(sel.Recv(), fn, "Post") {
				return entryMatch{
					mode:       modeBare,
					fnArgIdx:   argIndex(isMethodExpr),
					deadArgIdx: -1,
					recvExpr:   recv,
					isPost:     true,
				}, true
			}
			if a.isPlatformMethod(sel.Recv(), fn, "Run") {
				return entryMatch{
					mode:       modeBare,
					fnArgIdx:   argIndex(isMethodExpr),
					deadArgIdx: -1,
					recvExpr:   recv,
				}, true
			}
			return a.matchEntryFunc(fn, recv, isMethodExpr)
		}
		fn, _ := a.info.Uses[x.Sel].(*types.Func)
		return a.matchEntryFunc(fn, nil, false)
	default:
		return entryMatch{}, false
	}
}

func (a *guardAnalyzer) matchEntryFunc(fn *types.Func, recv ast.Expr, isMethodExpr bool) (entryMatch, bool) {
	if fn == nil {
		return entryMatch{}, false
	}
	switch fn {
	case a.syms.onMainFn, a.syms.onAnyMainFn:
		return entryMatch{mode: modeGuarded, fnArgIdx: 1, deadArgIdx: -1}, true
	case a.syms.dispatchMainFn:
		return entryMatch{mode: modeGuarded, fnArgIdx: 6, deadArgIdx: 1}, true
	case a.syms.whenMenuOpensFn:
		return entryMatch{mode: modeBare, fnArgIdx: 1, deadArgIdx: -1}, true
	case a.syms.postMethod:
		return entryMatch{
			mode:       modeBare,
			fnArgIdx:   argIndex(isMethodExpr),
			deadArgIdx: -1,
			recvExpr:   recv,
			isPost:     true,
		}, true
	case a.syms.runMethod:
		return entryMatch{
			mode:       modeBare,
			fnArgIdx:   argIndex(isMethodExpr),
			deadArgIdx: -1,
			recvExpr:   recv,
		}, true
	default:
		return entryMatch{}, false
	}
}

func (a *guardAnalyzer) isPlatformMethod(recv types.Type, fn *types.Func, name string) bool {
	if fn == nil || fn.Name() != name || a.syms.platformIface == nil || recv == nil {
		return false
	}
	return types.Implements(recv, a.syms.platformIface) || types.Implements(types.NewPointer(recv), a.syms.platformIface)
}

func (a *guardAnalyzer) isNonGUIMainQueueSend(stmt *ast.SendStmt) bool {
	if a.syms.nonGUIMainQueueVar == nil {
		return false
	}
	return a.identObject(unwrapParens(stmt.Chan)) == a.syms.nonGUIMainQueueVar
}

func (a *guardAnalyzer) isDetachedCallbackCall(call *ast.CallExpr) bool {
	_, ok := a.detachedCallbackArgIndex(call)
	return ok
}

func (a *guardAnalyzer) detachedCallbackArgIndex(call *ast.CallExpr) (int, bool) {
	fun := unwrapParens(call.Fun)
	switch x := fun.(type) {
	case *ast.Ident:
		fn, _ := a.info.Uses[x].(*types.Func)
		if isPkgFunc(fn, "time", "AfterFunc") {
			return 1, true
		}
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			if fn != nil && fn.Name() == "Cleanup" && a.isTestingTB(sel.Recv()) {
				return argIndex(sel.Kind() == types.MethodExpr), true
			}
			return -1, false
		}
		fn, _ := a.info.Uses[x.Sel].(*types.Func)
		if isPkgFunc(fn, "time", "AfterFunc") {
			return 1, true
		}
	}
	return -1, false
}

func (a *guardAnalyzer) passthroughCallbackArgIndex(call *ast.CallExpr) (int, bool) {
	fun := unwrapParens(call.Fun)
	switch x := fun.(type) {
	case *ast.Ident:
		fn, _ := a.info.Uses[x].(*types.Func)
		if fn != nil && fn == a.syms.withPoolFn {
			return 0, true
		}
		if isPkgFunc(fn, "testing", "AllocsPerRun") {
			return 1, true
		}
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			if fn != nil && fn == a.syms.readPasteboardMethod {
				return argIndex(sel.Kind() == types.MethodExpr), true
			}
			return -1, false
		}
		fn, _ := a.info.Uses[x.Sel].(*types.Func)
		if fn != nil && fn == a.syms.withPoolFn {
			return 0, true
		}
		if isPkgFunc(fn, "testing", "AllocsPerRun") {
			return 1, true
		}
	}
	return -1, false
}

func (a *guardAnalyzer) directExprTargets(expr ast.Expr) []funcTarget {
	return a.resolveTargetsWithSeen(expr, walkCtx{}, map[types.Object]bool{})
}

func (a *guardAnalyzer) resolveExprTargets(expr ast.Expr, ctx walkCtx) []funcTarget {
	return a.resolveTargetsWithSeen(expr, ctx, map[types.Object]bool{})
}

func (a *guardAnalyzer) resolveTargetsWithSeen(expr ast.Expr, ctx walkCtx, seen map[types.Object]bool) []funcTarget {
	switch x := unwrapParens(expr).(type) {
	case *ast.FuncLit:
		return []funcTarget{{kind: targetLit, lit: x}}
	case *ast.Ident:
		obj := a.info.Uses[x]
		if obj == nil {
			return nil
		}
		if fn, ok := obj.(*types.Func); ok {
			return []funcTarget{a.targetForFunc(fn, nil, nil)}
		}
		return a.targetsForObject(obj, ctx, seen)
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			return a.targetsForSelection(x, sel, ctx, seen)
		}
		if fn, ok := a.info.Uses[x.Sel].(*types.Func); ok {
			return []funcTarget{a.targetForFunc(fn, nil, nil)}
		}
		if obj := a.info.Uses[x.Sel]; obj != nil {
			return a.targetsForObject(obj, ctx, seen)
		}
	}
	return nil
}

func (a *guardAnalyzer) targetsForObject(obj types.Object, ctx walkCtx, seen map[types.Object]bool) []funcTarget {
	if obj == nil || seen[obj] {
		return nil
	}
	seen[obj] = true
	if v, ok := obj.(*types.Var); ok {
		if bound := ctx.paramFuncs[v]; len(bound) > 0 {
			return bound
		}
	}
	var out []funcTarget
	outSeen := map[string]bool{}
	appendUnique := func(ft funcTarget) {
		id := ft.id()
		if !outSeen[id] {
			outSeen[id] = true
			out = append(out, ft)
		}
	}
	for _, ft := range a.varFuncs[obj] {
		if ft.kind == targetVar {
			for _, resolved := range a.targetsForObject(ft.obj, ctx, seen) {
				appendUnique(resolved)
			}
			continue
		}
		appendUnique(ft)
	}
	return out
}

func (a *guardAnalyzer) targetsForSelection(selExpr *ast.SelectorExpr, sel *types.Selection, ctx walkCtx, seen map[types.Object]bool) []funcTarget {
	if sel.Kind() == types.FieldVal {
		return a.targetsForObject(sel.Obj(), ctx, seen)
	}
	fn, ok := sel.Obj().(*types.Func)
	if !ok {
		return nil
	}
	if kind, name := a.classifyForbiddenFunc(fn, sel.Recv()); kind != forbidNone {
		return []funcTarget{{kind: targetForbidden, fn: fn, forbid: kind, name: name}}
	}
	recvExpr := selExpr.X
	if sel.Kind() == types.MethodExpr {
		recvExpr = nil
	}
	if iface, isIface := sel.Recv().Underlying().(*types.Interface); isIface {
		if impls := a.resolveIfaceMethodTargets(iface, recvExpr, fn.Name(), ctx); len(impls) > 0 {
			return impls
		}
	}
	return []funcTarget{a.targetForFunc(fn, sel.Recv(), recvExpr)}
}

func (a *guardAnalyzer) resolveIfaceMethodTargets(iface *types.Interface, recvExpr ast.Expr, methodName string, ctx walkCtx) []funcTarget {
	concreteTypes := a.resolveExprConcreteTypes(recvExpr, ctx)
	if len(concreteTypes) == 0 && iface != nil && a.ifaceDeclaredInPkg(iface) {
		concreteTypes = a.implementorsOf(iface)
	}
	var out []funcTarget
	for _, typ := range concreteTypes {
		obj, _, _ := types.LookupFieldOrMethod(typ, false, a.syms.pkg, methodName)
		fn, ok := obj.(*types.Func)
		if !ok {
			continue
		}
		out = append(out, a.targetForFunc(fn, typ, recvExpr))
	}
	return out
}

func (a *guardAnalyzer) ifaceDeclaredInPkg(target *types.Interface) bool {
	for _, name := range a.syms.pkg.Scope().Names() {
		tn, ok := a.syms.pkg.Scope().Lookup(name).(*types.TypeName)
		if !ok {
			continue
		}
		if iface, ok := tn.Type().Underlying().(*types.Interface); ok && types.Identical(iface, target) {
			return true
		}
	}
	return false
}

func (a *guardAnalyzer) implementorsOf(iface *types.Interface) []types.Type {
	if cached, ok := a.ifaceImpls[iface]; ok {
		return cached
	}
	var impls []types.Type
	for _, typ := range a.namedTypes {
		if types.Implements(typ, iface) {
			impls = append(impls, typ)
		}
	}
	a.ifaceImpls[iface] = impls
	return impls
}

func (a *guardAnalyzer) resolveExprConcreteTypes(expr ast.Expr, ctx walkCtx) []types.Type {
	if expr == nil {
		return nil
	}
	expr = unwrapParens(expr)
	if typ := a.concreteTypeOfExpr(expr); typ != nil {
		return []types.Type{typ}
	}
	obj := a.identObject(expr)
	return a.resolveTypesForObject(obj, ctx, map[types.Object]bool{})
}

func (a *guardAnalyzer) resolveTypesForObject(obj types.Object, ctx walkCtx, seen map[types.Object]bool) []types.Type {
	if obj == nil || seen[obj] {
		return nil
	}
	seen[obj] = true
	if v, ok := obj.(*types.Var); ok {
		if bound := ctx.paramTypes[v]; len(bound) > 0 {
			return bound
		}
	}
	var out []types.Type
	appendUnique := func(typ types.Type) {
		for _, existing := range out {
			if types.Identical(existing, typ) {
				return
			}
		}
		out = append(out, typ)
	}
	for _, typ := range a.varTypes[obj] {
		appendUnique(typ)
	}
	for _, src := range a.varTypeAliases[obj] {
		for _, typ := range a.resolveTypesForObject(src, ctx, seen) {
			appendUnique(typ)
		}
	}
	return out
}

func (a *guardAnalyzer) concreteTypeOfExpr(expr ast.Expr) types.Type {
	tv, ok := a.info.Types[unwrapParens(expr)]
	if !ok || tv.Type == nil {
		return nil
	}
	t := types.Unalias(tv.Type)
	if t == types.Typ[types.UntypedNil] {
		return nil
	}
	if _, isIface := t.Underlying().(*types.Interface); isIface {
		return nil
	}
	return t
}

func (a *guardAnalyzer) targetForFunc(fn *types.Func, recvType types.Type, recvExpr ast.Expr) funcTarget {
	if kind, name := a.classifyForbiddenFunc(fn, recvType); kind != forbidNone {
		return funcTarget{kind: targetForbidden, fn: fn, forbid: kind, name: name, recv: recvExpr}
	}
	if decl := a.funcDecls[fn]; decl != nil {
		return funcTarget{kind: targetDecl, fn: fn, decl: decl, recv: recvExpr}
	}
	return funcTarget{kind: targetFunc, fn: fn, recv: recvExpr}
}

func (a *guardAnalyzer) classifyForbiddenFunc(fn *types.Func, recv types.Type) (forbiddenKind, string) {
	if fn == nil {
		return forbidNone, ""
	}
	if fn == a.syms.mainFailFn || fn == a.syms.mainFatalfFn {
		return forbidMainFail, fn.Name()
	}
	if isPkgFunc(fn, "runtime", "Goexit") {
		return forbidGoexit, "runtime.Goexit"
	}
	if isTBAbortMethodName(fn.Name()) && a.isTestingTB(recv) {
		return forbidTBAbort, recv.String() + "." + fn.Name()
	}
	return forbidNone, ""
}

func isTBAbortMethodName(name string) bool {
	switch name {
	case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow":
		return true
	default:
		return false
	}
}

func (a *guardAnalyzer) isTestingTB(recv types.Type) bool {
	if a.syms.testingTB == nil || recv == nil {
		return false
	}
	return types.Implements(recv, a.syms.testingTB) || types.Implements(types.NewPointer(recv), a.syms.testingTB)
}

func isPkgFunc(fn *types.Func, pkgPath, name string) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath && fn.Name() == name
}

func (a *guardAnalyzer) directCalleeFunc(fun ast.Expr) *types.Func {
	switch x := unwrapParens(fun).(type) {
	case *ast.Ident:
		fn, _ := a.info.Uses[x].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			return fn
		}
		fn, _ := a.info.Uses[x.Sel].(*types.Func)
		return fn
	default:
		return nil
	}
}

func (a *guardAnalyzer) funcParamVars(decl *ast.FuncDecl) []*types.Var {
	if decl == nil || decl.Type.Params == nil {
		return nil
	}
	var out []*types.Var
	for _, field := range decl.Type.Params.List {
		for _, name := range field.Names {
			if v, ok := a.info.Defs[name].(*types.Var); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

func (a *guardAnalyzer) lhsObject(expr ast.Expr) types.Object {
	switch x := unwrapParens(expr).(type) {
	case *ast.Ident:
		if obj := a.info.Defs[x]; obj != nil {
			return obj
		}
		return a.info.Uses[x]
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			return sel.Obj()
		}
		return a.info.Uses[x.Sel]
	default:
		return nil
	}
}

func (a *guardAnalyzer) identObject(expr ast.Expr) types.Object {
	switch x := expr.(type) {
	case *ast.Ident:
		return a.info.Uses[x]
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil && sel.Kind() == types.FieldVal {
			return sel.Obj()
		}
		return a.info.Uses[x.Sel]
	default:
		return nil
	}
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

func argIndex(isMethodExpr bool) int {
	if isMethodExpr {
		return 1
	}
	return 0
}

func appendChain(chain []string, label string) []string {
	out := make([]string, len(chain)+1)
	copy(out, chain)
	out[len(chain)] = label
	return out
}

// --- Synthetic positive/negative matrix ---

const syntheticHarnessSrc = `package darwin

import (
	"sync/atomic"
	"testing"
	"time"
)

type app struct{}

func (a *app) Post(fn func())                  {}
func (a *app) Run(ready func()) error          { return nil }
func (a *app) readPasteboard(read func())      {}
func (a *app) drainPosted()                    {}
func (a *app) drainPostedBatch(wake func())    {}

var (
	gui             *app
	nonGUIMainQueue = make(chan func(), 1)
	mainPumpDead    atomic.Bool
)

func mainFail(args ...any)                   {}
func mainFatalf(format string, args ...any)  {}
func onMain(t *testing.T, fn func())         {}
func onAnyMain(t *testing.T, fn func())      {}
func whenMenuOpens(menu int, fn func())      {}
func withPool(fn func())                     {}
func drainAppQueue(a *app)                   {}
func dispatchMain(tb testing.TB, dead *atomic.Bool, enqueue func(func()), timeout time.Duration, checkHidden bool, label string, fn func()) {
}
`

func checkSynthetic(t *testing.T, extra map[string]string) []violation {
	t.Helper()
	exports := loadExportMap(t, nil, []string{
		"sync/atomic",
		"testing",
		"time",
		"runtime",
		darwinPlatformImportPath,
	})
	fs := token.NewFileSet()
	all := map[string]string{"harness_test.go": syntheticHarnessSrc}
	maps.Copy(all, extra)

	names := slices.Collect(maps.Keys(all))
	sort.Strings(names)
	files := make([]*ast.File, 0, len(names))
	for _, name := range names {
		f, err := parser.ParseFile(fs, name, all[name], 0)
		if err != nil {
			t.Fatalf("parse synthetic %s: %v", name, err)
		}
		files = append(files, f)
	}
	info := newTypesInfo()
	imp := importer.ForCompiler(fs, "gc", exportOpener(exports))
	pkg, err := (&types.Config{Importer: imp}).Check("example.com/synth/darwin", fs, files, info)
	if err != nil {
		t.Fatalf("type-check synthetic package: %v", err)
	}
	syms := loadSymbols(pkg, pkg)
	return newGuardAnalyzer(fs, info, syms, files).run()
}

func checkSyntheticWithXTest(t *testing.T, xtestSrc string) []violation {
	t.Helper()
	exports := loadExportMap(t, nil, []string{
		"sync/atomic",
		"testing",
		"time",
		"runtime",
		darwinPlatformImportPath,
	})
	fs := token.NewFileSet()
	harness, err := parser.ParseFile(fs, "harness_test.go", syntheticHarnessSrc+"\nfunc ExportedOnMain(t *testing.T, fn func()) { onMain(t, fn) }\n", 0)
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
	ximp := memoryFallbackImporter{target: pkg, base: imp}
	xpkg, err := (&types.Config{Importer: ximp}).Check("example.com/synth/darwin_test", fs, []*ast.File{xf}, xinfo)
	if err != nil {
		t.Fatalf("type-check synth xtest: %v", err)
	}
	xsyms := loadSymbols(pkg, xpkg)
	return newGuardAnalyzer(fs, xinfo, xsyms, []*ast.File{xf}).run()
}

func assertViolations(t *testing.T, got []violation, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		var lines []string
		for _, v := range got {
			lines = append(lines, v.format())
		}
		t.Fatalf("got %d violation(s), want %d:\ngot:\n%s\nwant substrings: %v", len(got), len(want), strings.Join(lines, "\n"), want)
	}
	for i, substr := range want {
		formatted := got[i].format()
		if !strings.Contains(formatted, substr) {
			t.Errorf("violation[%d] = %q, want substring %q", i, formatted, substr)
		}
	}
}

func TestMainThreadGuardSynthetic(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name: "AliasesRenamedDotImportAndShadowing",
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

func TestCases(t *testing.T) {
	var mt *myT = t
	var tb myTB = t
	var ma *myApp = gui
	var fa fakeApp
	onMain(t, func() {
		shadow()
		fa.Post(func() { t.Fatal("not-app-post") })
		rt.Goexit()
		Goexit()
		mt.Fatal("a")
		tb.Fatalf("b")
		t.FailNow()
		t.Skip("c")
		t.Skipf("d")
		t.SkipNow()
		t.Error("ok")
		t.Log("ok")
		mainFail("ok-in-guarded")
		mainFatalf("ok-in-guarded")
	})
	ma.Post(func() {
		t.Fatal("alias-app-post")
	})
}
`,
			},
			want: []string{
				"runtime.Goexit call inside guarded",
				"runtime.Goexit call inside guarded",
				".Fatal call inside guarded",
				".Fatalf call inside guarded",
				".FailNow call inside guarded",
				".Skip call inside guarded",
				".Skipf call inside guarded",
				".SkipNow call inside guarded",
				".Fatal call inside bare",
			},
		},
		{
			name: "IndirectVarFieldMethodExprAndInterface",
			files: map[string]string{
				"a_test.go": `package darwin
import "testing"

type runner interface{ run() }
type badRunner struct{ t *testing.T }
func (b *badRunner) run() { b.t.Fatal("iface-bad") }
type goodRunner struct{ t *testing.T }
func (g *goodRunner) run() { g.t.Error("iface-ok") }

type holder struct{ cb func() }

func wrapAlias(cb func()) {
	local := cb
	local()
}

func TestIndirect(t *testing.T) {
	fn := func() { t.Fatal("var-fn") }
	onMain(t, fn)

	var h holder
	h.cb = func() { t.Fatalf("field-fn") }
	onAnyMain(t, h.cb)

	lit := holder{cb: func() { t.SkipNow() }}
	onMain(t, lit.cb)

	var fatalVal = t.Fatal
	onMain(t, func() { fatalVal("method-val") })

	onMain(t, func() { (*testing.T).Fatalf(t, "method-expr") })

	post := gui.Post
	aliasPost := post
	aliasPost(func() { t.Fatal("indirect-post") })

	var rBad runner = &badRunner{t: t}
	onMain(t, rBad.run)

	var rGood runner = &goodRunner{t: t}
	onMain(t, rGood.run)

	onMain(t, func() {
		wrapAlias(func() { t.Fatal("param-local-alias") })
	})

	wireDeferredAlias(t)
	onMain(t, deferredAlias)
	onMain(t, deferredRunnerAlias.run)
}
`,
				"b_test.go": `package darwin
import "testing"

var (
	deferredAlias       func()
	deferredOrig        func()
	deferredRunnerAlias runner
	deferredRunnerOrig  runner
)

func wireDeferredAlias(t *testing.T) {
	deferredAlias = deferredOrig
	deferredOrig = func() { t.Fatal("reverse-order-alias") }
	deferredRunnerAlias = deferredRunnerOrig
	deferredRunnerOrig = &badRunner{t: t}
}
`,
			},
			want: []string{
				".Fatal call inside guarded",   // a_test.go: badRunner.run (via rBad/deferredRunnerAlias)
				".Fatal call inside guarded",   // a_test.go: fn var
				".Fatalf call inside guarded",  // a_test.go: h.cb field
				".SkipNow call inside guarded", // a_test.go: lit.cb field
				".Fatal call inside guarded",   // a_test.go: fatalVal method value
				".Fatalf call inside guarded",  // a_test.go: (*testing.T).Fatalf method expr
				".Fatal call inside bare",      // a_test.go: aliasPost -> gui.Post
				".Fatal call inside guarded",   // a_test.go: wrapAlias -> local := cb
				".Fatal call inside guarded",   // b_test.go: reverse-order deferredAlias
			},
		},
		{
			name: "CrossFileHelpersAndRecursion",
			files: map[string]string{
				"a_test.go": `package darwin
import "testing"

func runWith(cb func()) { cb() }

func TestCrossFile(t *testing.T) {
	runWith(func() { t.Fatal("outside-ok") })
	onMain(t, func() {
		runWith(func() { t.Error("inside-ok") })
		runWith(func() { t.Fatal("inside-bad") })
		stepOne(t)
		ping(t, 2, false)
		ping(t, 2, true)
	})
}
`,
				"b_test.go": `package darwin
import "testing"

func stepOne(t *testing.T) { stepTwo(t) }
func stepTwo(t *testing.T) { t.Skipf("cross-file") }

func ping(t *testing.T, n int, fail bool) {
	if n <= 0 {
		if fail {
			t.Fatal("mutual-rec")
		}
		return
	}
	pong(t, n-1, fail)
}

func pong(t *testing.T, n int, fail bool) {
	ping(t, n-1, fail)
}
`,
			},
			want: []string{
				".Fatal call inside guarded",
				".Skipf call inside guarded",
				".Fatal call inside guarded",
			},
		},
		{
			name: "ControlFlowDeferGoCleanupAfterFuncAndPassthrough",
			files: map[string]string{
				"case_test.go": `package darwin
import (
	"testing"
	"time"
)

func mustValue(t *testing.T) func() {
	t.Fatal("arg-eval-on-main")
	return func() {}
}

func TestControlFlow(t *testing.T) {
	onMain(t, func() {
		defer func() { t.Fatal("defer-bad") }()
		defer t.FailNow()
		go func() { t.Fatal("go-ok") }()
		go func() {
			onMain(t, func() { t.Fatal("nested-in-go-bad") })
		}()
		go mustValue(t)()
		t.Cleanup(func() { t.Fatal("cleanup-ok") })
		time.AfterFunc(0, func() { t.Fatal("timer-ok") })
		_ = testing.AllocsPerRun(1, func() { t.Fatal("allocs-bad") })
		withPool(func() { t.Skip("pool-bad") })
		gui.readPasteboard(func() { t.FailNow() })
	})
}
`,
			},
			want: []string{
				".Fatal call inside guarded",
				".Fatal call inside guarded",
				".FailNow call inside guarded",
				".Fatal call inside guarded",
				".Fatal call inside guarded",
				".Skip call inside guarded",
				".FailNow call inside guarded",
			},
		},
		{
			name: "EntryModesGuardedBareSyncPostAndIsolatedDead",
			files: map[string]string{
				"case_test.go": `package darwin
import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestModes(t *testing.T, p platform.Platform) {
	var dead atomic.Bool
	var timeoutDead atomic.Bool
	dispatchMain(t, &dead, func(func()) {}, 0, false, "iso", func() {
		runtime.Goexit()
		t.Fatal("iso-ok")
	})
	dispatchMain(t, &timeoutDead, func(func()) {}, 0, false, "to", func() {
		t.Fatal("iso-timeout-ok")
	})
	dispatchMain(t, &mainPumpDead, func(func()) {}, 0, false, "live", func() {
		mainFail("ok")
		t.Fatal("live-bad")
	})
	aliasedDead := &mainPumpDead
	dispatchMain(t, aliasedDead, func(func()) {}, 0, false, "aliased-dead", func() {
		t.Fatal("aliased-dead-bad")
	})
	onMain(t, func() {
		dispatchMain(t, &dead, func(func()) {}, 0, false, "iso-nested", func() {
			runtime.Goexit()
		})
	})

	gui.Post(func() {
		mainFail("bare-post-mf")
		t.Fatal("bare-post-fatal")
	})
	p.Post(func() {
		mainFatalf("plat-post-mf")
	})
	gui.Run(func() {
		t.Fatal("run-fatal")
	})
	p.Run(func() {
		mainFail("plat-run-mf")
	})
	whenMenuOpens(1, func() {
		t.Fatal("menu-fatal")
	})
	nonGUIMainQueue <- func() {
		mainFail("queue-mf")
	}

	// Valid sync-post exemptions allow t.Fatal* but still reject mainFail*.
	a := &app{}
	a.Post(func() {
		a.Post(func() { t.Fatal("nested-sync-ok") })
		t.Fatal("sync-ok")
		mainFail("sync-mf-bad")
	})
	a.drainPostedBatch(func() {})

	b := &app{}
	b.Post(func() { t.Fatal("sync-drained-ok") })
	b.drainPosted()

	c := &app{}
	c.Post(func() { t.Fatal("sync-appq-ok") })
	drainAppQueue(c)

	// Invalid sync-post cases remain modeBare.
	alias := gui
	alias.Post(func() { t.Fatal("alias-gui-bad") })
	alias.drainPosted()

	undrained := &app{}
	undrained.Post(func() { t.Fatal("undrained-bad") })

	onMain(t, func() {
		local := &app{}
		local.Post(func() { t.Fatal("in-main-bad") })
		local.drainPosted()
	})

	mainDrained := &app{}
	mainDrained.Post(func() { t.Fatal("drained-on-main-bad") })
	onMain(t, func() {
		mainDrained.drainPosted()
	})

	go func() {
		detached := &app{}
		detached.Post(func() { t.Fatal("detached-sync-bad") })
		detached.drainPosted()
	}()
}
`,
			},
			want: []string{
				".Fatal call inside guarded",
				".Fatal call inside guarded",
				"mainFail call inside bare",
				".Fatal call inside bare",
				"mainFatalf call inside bare",
				".Fatal call inside bare",
				"mainFail call inside bare",
				".Fatal call inside bare",
				"mainFail call inside bare",
				"mainFail call inside sync-post",
				".Fatal call inside bare",
				".Fatal call inside bare",
				".Fatal call inside bare",
				".Fatal call inside bare",
				".Fatal call inside bare",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkSynthetic(t, tc.files)
			assertViolations(t, got, tc.want...)
		})
	}

	t.Run("XTestExternalPackage", func(t *testing.T) {
		got := checkSyntheticWithXTest(t, `package darwin_test
import (
	"testing"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestExt(t *testing.T, p platform.Platform) {
	p.Post(func() {
		t.Fatal("xtest-bare-post")
	})
}
`)
		assertViolations(t, got, ".Fatal call inside bare")
	})
}
