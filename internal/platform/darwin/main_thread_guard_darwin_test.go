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

const (
	darwinPlatformImportPath = "github.com/linuxsong/ambi/internal/platform"
	metricsBuildTag          = "ambi_metrics"
	maxCallDepth             = 16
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

type exportCache struct {
	mu     sync.Mutex
	byTags map[string]map[string]string
}

var sharedExports = exportCache{
	byTags: map[string]map[string]string{},
}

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
		loaded = append(loaded, loadDarwinView(t, view))
	}
	assertAllTestFilesCovered(t, loaded)

	for _, lp := range loaded {
		t.Run("RealPackage/"+lp.view.name, func(t *testing.T) {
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
		impPath, exportPath, ok := strings.Cut(sc.Text(), "=")
		if ok && impPath != "" && exportPath != "" {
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
	a := newGuardAnalyzer(lp.fs, lp.pkg, lp.info, syms, lp.files)
	violations := a.run()

	if len(lp.xfiles) > 0 && lp.xpkg != nil {
		xsyms := loadSymbols(lp.pkg, lp.xpkg)
		xa := newGuardAnalyzer(lp.fs, lp.xpkg, lp.xinfo, xsyms, lp.xfiles)
		xa.importDecls(lp.files, lp.info)
		violations = append(violations, xa.run()...)
	}
	return violations
}

type guardSymbols struct {
	targetPkg          *types.Package
	testingTB          *types.Interface
	platformIface      *types.Interface
	platformPostMethod *types.Func
	platformRunMethod  *types.Func
	postMethod         *types.Func
	runMethod          *types.Func
	drainPostedMethod  *types.Func
	drainPostedBatchFn *types.Func
	mainFailFn         *types.Func
	mainFatalfFn       *types.Func
	onMainFn           *types.Func
	onAnyMainFn        *types.Func
	dispatchMainFn     *types.Func
	whenMenuOpensFn    *types.Func
	drainAppQueueFn    *types.Func
	guiVar             *types.Var
	nonGUIMainQueueVar *types.Var
	mainPumpDeadVar    *types.Var
}

func loadSymbols(targetPkg, importRoot *types.Package) guardSymbols {
	syms := guardSymbols{targetPkg: targetPkg}
	if testingPkg := findImportedPkg(importRoot, "testing"); testingPkg != nil {
		if obj := testingPkg.Scope().Lookup("TB"); obj != nil {
			syms.testingTB, _ = obj.Type().Underlying().(*types.Interface)
		}
	}
	if platPkg := findImportedPkg(importRoot, darwinPlatformImportPath); platPkg != nil {
		if obj := platPkg.Scope().Lookup("Platform"); obj != nil {
			if iface, ok := obj.Type().Underlying().(*types.Interface); ok {
				syms.platformIface = iface
				syms.platformPostMethod = lookupMethod(iface, platPkg, "Post")
				syms.platformRunMethod = lookupMethod(iface, platPkg, "Run")
			}
		}
	}

	scope := targetPkg.Scope()
	syms.mainFailFn, _ = scope.Lookup("mainFail").(*types.Func)
	syms.mainFatalfFn, _ = scope.Lookup("mainFatalf").(*types.Func)
	syms.onMainFn, _ = scope.Lookup("onMain").(*types.Func)
	syms.onAnyMainFn, _ = scope.Lookup("onAnyMain").(*types.Func)
	syms.dispatchMainFn, _ = scope.Lookup("dispatchMain").(*types.Func)
	syms.whenMenuOpensFn, _ = scope.Lookup("whenMenuOpens").(*types.Func)
	syms.drainAppQueueFn, _ = scope.Lookup("drainAppQueue").(*types.Func)
	syms.guiVar, _ = scope.Lookup("gui").(*types.Var)
	syms.nonGUIMainQueueVar, _ = scope.Lookup("nonGUIMainQueue").(*types.Var)
	syms.mainPumpDeadVar, _ = scope.Lookup("mainPumpDead").(*types.Var)

	if appObj, ok := scope.Lookup("app").(*types.TypeName); ok {
		if named, ok := appObj.Type().(*types.Named); ok {
			ptr := types.NewPointer(named)
			syms.postMethod = lookupMethod(ptr, targetPkg, "Post")
			syms.runMethod = lookupMethod(ptr, targetPkg, "Run")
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

type funcValKind uint8

const (
	valDecl funcValKind = iota
	valLit
	valFunc
	valForbidden
)

type funcVal struct {
	kind         funcValKind
	fn           *types.Func
	decl         *ast.FuncDecl
	lit          *ast.FuncLit
	env          *lexEnv
	info         *types.Info
	isMethodExpr bool
	recvVar      *types.Var
	recvIsGUI    bool
	recvType     types.Type
	forbid       forbiddenKind
	name         string
}

func (fv funcVal) id() string {
	switch fv.kind {
	case valDecl:
		return fmt.Sprintf("D:%p", fv.decl)
	case valLit:
		return fmt.Sprintf("L:%p", fv.lit)
	case valFunc:
		return fmt.Sprintf("F:%p", fv.fn)
	case valForbidden:
		return fmt.Sprintf("X:%d:%s", fv.forbid, fv.name)
	default:
		return "?"
	}
}

type binding struct {
	funcs              []funcVal
	types              []types.Type
	fields             map[*types.Var]binding
	isGUI              bool
	hasIsolatedDead    bool
	hasNonIsolatedDead bool
	varObj             *types.Var
}

func (b binding) empty() bool {
	return len(b.funcs) == 0 && len(b.types) == 0 && len(b.fields) == 0 && !b.isGUI && !b.hasIsolatedDead && !b.hasNonIsolatedDead && b.varObj == nil
}

func (b binding) isolatedDead() bool {
	return b.hasIsolatedDead && !b.hasNonIsolatedDead
}

func mergeBinding(dst, src binding) binding {
	for _, fv := range src.funcs {
		dst = appendUniqueFunc(dst, fv)
	}
	for _, typ := range src.types {
		dst = appendUniqueType(dst, typ)
	}
	if len(src.fields) > 0 {
		if dst.fields == nil {
			dst.fields = map[*types.Var]binding{}
		}
		for k, v := range src.fields {
			dst.fields[k] = mergeBinding(dst.fields[k], v)
		}
	}
	dst.isGUI = dst.isGUI || src.isGUI
	dst.hasIsolatedDead = dst.hasIsolatedDead || src.hasIsolatedDead
	dst.hasNonIsolatedDead = dst.hasNonIsolatedDead || src.hasNonIsolatedDead
	if dst.varObj == nil {
		dst.varObj = src.varObj
	}
	return dst
}

func appendUniqueFunc(b binding, fv funcVal) binding {
	id := fv.id()
	for _, existing := range b.funcs {
		if existing.id() == id && existing.isMethodExpr == fv.isMethodExpr && existing.recvIsGUI == fv.recvIsGUI && existing.recvVar == fv.recvVar {
			return b
		}
	}
	b.funcs = append(b.funcs, fv)
	return b
}

func appendUniqueType(b binding, typ types.Type) binding {
	for _, existing := range b.types {
		if types.Identical(existing, typ) {
			return b
		}
	}
	b.types = append(b.types, typ)
	return b
}

type lexEnv struct {
	parent *lexEnv
	vars   map[*types.Var]binding
}

func newLexEnv(parent *lexEnv) *lexEnv {
	return &lexEnv{parent: parent, vars: map[*types.Var]binding{}}
}

func (e *lexEnv) lookup(v *types.Var) binding {
	for cur := e; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[v]; ok {
			return b
		}
	}
	return binding{}
}

func (e *lexEnv) setLocal(v *types.Var, b binding) {
	e.vars[v] = b
}

func (e *lexEnv) assign(v *types.Var, b binding) {
	for cur := e; cur != nil; cur = cur.parent {
		if prev, ok := cur.vars[v]; ok {
			cur.vars[v] = mergeBinding(prev, b)
			return
		}
	}
	e.vars[v] = b
}

func (e *lexEnv) digest(seen map[*lexEnv]bool) string {
	if e == nil || seen[e] {
		return ""
	}
	seen[e] = true
	var parts []string
	for v, b := range e.vars {
		if len(b.funcs) == 0 && len(b.types) == 0 && !b.isGUI && !b.hasIsolatedDead && !b.hasNonIsolatedDead {
			continue
		}
		var items []string
		for _, fv := range b.funcs {
			items = append(items, fv.id())
		}
		for _, typ := range b.types {
			items = append(items, "T:"+typ.String())
		}
		if b.isGUI {
			items = append(items, "GUI")
		}
		if b.hasIsolatedDead {
			items = append(items, "ISO")
		}
		if b.hasNonIsolatedDead {
			items = append(items, "NONISO")
		}
		sort.Strings(items)
		parts = append(parts, fmt.Sprintf("%p=[%s]", v, strings.Join(items, ",")))
	}
	sort.Strings(parts)
	parent := e.parent.digest(seen)
	if parent == "" {
		return strings.Join(parts, ";")
	}
	if len(parts) == 0 {
		return parent
	}
	return parent + "|" + strings.Join(parts, ";")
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
	return fmt.Sprintf("%s: forbidden %s (%s) call inside %s main-thread context%s", v.pos, v.name, v.kind, v.mode, chain)
}

type localSyncMeta struct {
	drained map[*types.Var]bool
	guiVars map[*types.Var]bool
}

type walkCtx struct {
	mode     entryMode
	info     *types.Info
	env      *lexEnv
	syncMeta localSyncMeta
	rets     []binding
	depth    int
	chain    []string
}

type visitKey struct {
	mode   entryMode
	node   ast.Node
	envKey string
}

type entryKind uint8

const (
	entryNone entryKind = iota
	entryGuarded
	entryDispatchMain
	entryBare
	entryPost
)

type guardAnalyzer struct {
	fs          *token.FileSet
	analyzedPkg *types.Package
	info        *types.Info
	syms        guardSymbols
	files       []*ast.File
	funcDecls   map[*types.Func]*ast.FuncDecl
	declInfos   map[*ast.FuncDecl]*types.Info
	pkgVars     map[*types.Var]binding
	pkgInits    []ast.Expr
	active      map[visitKey]bool
	visited     map[visitKey]bool
	retCache    map[visitKey][]binding
	seenViols   map[violationKey]bool
	violations  []violation
}

func newGuardAnalyzer(fs *token.FileSet, analyzedPkg *types.Package, info *types.Info, syms guardSymbols, files []*ast.File) *guardAnalyzer {
	return &guardAnalyzer{
		fs:          fs,
		analyzedPkg: analyzedPkg,
		info:        info,
		syms:        syms,
		files:       files,
		funcDecls:   map[*types.Func]*ast.FuncDecl{},
		declInfos:   map[*ast.FuncDecl]*types.Info{},
		pkgVars:     map[*types.Var]binding{},
		active:      map[visitKey]bool{},
		visited:     map[visitKey]bool{},
		retCache:    map[visitKey][]binding{},
		seenViols:   map[violationKey]bool{},
	}
}

func (a *guardAnalyzer) importDecls(files []*ast.File, info *types.Info) {
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if obj, ok := info.Defs[fn.Name].(*types.Func); ok {
				a.funcDecls[obj] = fn
				a.declInfos[fn] = info
			}
		}
	}
}

func (a *guardAnalyzer) run() []violation {
	a.importDecls(a.files, a.info)
	if a.syms.guiVar != nil {
		a.pkgVars[a.syms.guiVar] = binding{isGUI: true}
	}
	a.indexPackageVars()

	for _, initExpr := range a.pkgInits {
		ctx := walkCtx{mode: modeNone, info: a.info, env: newLexEnv(nil)}
		a.evalExpr(initExpr, &ctx)
	}
	for _, f := range a.files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if a.isEntryPrimitiveDecl(fn) {
				continue
			}
			initCtx := walkCtx{
				mode:     modeNone,
				info:     a.info,
				env:      newLexEnv(nil),
				syncMeta: a.collectLocalSyncMeta(fn.Body, a.info),
			}
			a.enterBody(fn, fn.Body, &initCtx)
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

func (a *guardAnalyzer) isEntryPrimitiveDecl(fn *ast.FuncDecl) bool {
	obj, _ := a.info.Defs[fn.Name].(*types.Func)
	switch obj {
	case a.syms.onMainFn, a.syms.onAnyMainFn, a.syms.dispatchMainFn, a.syms.whenMenuOpensFn:
		return obj != nil
	default:
		return false
	}
}

func (a *guardAnalyzer) isPackageVar(v *types.Var) bool {
	if v == nil || v.IsField() || v.Parent() == nil {
		return false
	}
	return v.Parent() == a.analyzedPkg.Scope() || v.Parent() == a.syms.targetPkg.Scope()
}

func (a *guardAnalyzer) indexPackageVars() {
	type pkgAssign struct {
		dst *types.Var
		rhs ast.Expr
	}
	var assigns []pkgAssign
	for _, f := range a.files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						break
					}
					// Collect every top-level initializer, including blank `_` vars.
					a.pkgInits = append(a.pkgInits, vs.Values[i])
					if v, ok := a.info.Defs[name].(*types.Var); ok && a.isPackageVar(v) {
						assigns = append(assigns, pkgAssign{dst: v, rhs: vs.Values[i]})
					}
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			x, ok := n.(*ast.AssignStmt)
			if !ok || (x.Tok != token.ASSIGN && x.Tok != token.DEFINE) || len(x.Lhs) != len(x.Rhs) {
				return true
			}
			for i, lhs := range x.Lhs {
				if v := a.varObject(unwrapParens(lhs), a.info); a.isPackageVar(v) {
					assigns = append(assigns, pkgAssign{dst: v, rhs: x.Rhs[i]})
				}
			}
			return true
		})
	}
	// Fixed-point propagation for package-level vars only so cross-file and
	// out-of-order aliases (e.g. deferredAlias = deferredOrig) resolve cleanly.
	for changed := true; changed; {
		changed = false
		for _, as := range assigns {
			b := a.quickPkgExprBinding(as.rhs)
			if b.empty() {
				continue
			}
			prev := a.pkgVars[as.dst]
			next := mergeBinding(prev, b)
			if len(next.funcs) != len(prev.funcs) || len(next.types) != len(prev.types) ||
				next.isGUI != prev.isGUI || next.hasIsolatedDead != prev.hasIsolatedDead ||
				next.hasNonIsolatedDead != prev.hasNonIsolatedDead {
				a.pkgVars[as.dst] = next
				changed = true
			}
		}
	}
}

func (a *guardAnalyzer) quickPkgExprBinding(expr ast.Expr) binding {
	switch x := unwrapParens(expr).(type) {
	case *ast.FuncLit:
		return binding{funcs: []funcVal{{kind: valLit, lit: x, env: newLexEnv(nil), info: a.info}}}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			if typ := a.concreteTypeOfExpr(x, a.info); typ != nil {
				return binding{types: []types.Type{typ}, hasNonIsolatedDead: a.isDeadVarAddr(x, a.info, false)}
			}
		}
	case *ast.Ident:
		if v, ok := a.info.Uses[x].(*types.Var); ok && a.isPackageVar(v) {
			return a.pkgVars[v]
		}
		if fn, ok := a.info.Uses[x].(*types.Func); ok {
			return binding{funcs: []funcVal{a.funcValForFunc(fn, nil, nil, false, a.info)}}
		}
	case *ast.SelectorExpr:
		if sel := a.info.Selections[x]; sel != nil {
			if fn, ok := sel.Obj().(*types.Func); ok {
				isME := sel.Kind() == types.MethodExpr
				var recvBinding binding
				if !isME {
					recvBinding = a.quickPkgExprBinding(x.X)
				}
				return binding{funcs: []funcVal{a.funcValForFunc(fn, sel.Recv(), &recvBinding, isME, a.info)}}
			}
		}
		if fn, ok := a.info.Uses[x.Sel].(*types.Func); ok {
			return binding{funcs: []funcVal{a.funcValForFunc(fn, nil, nil, false, a.info)}}
		}
	}
	if typ := a.concreteTypeOfExpr(expr, a.info); typ != nil {
		return binding{types: []types.Type{typ}}
	}
	return binding{}
}

func (a *guardAnalyzer) collectLocalSyncMeta(body *ast.BlockStmt, info *types.Info) localSyncMeta {
	meta := localSyncMeta{
		drained: map[*types.Var]bool{},
		guiVars: map[*types.Var]bool{},
	}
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
			if a.isNonGUIMainQueueSend(x, info) {
				return false
			}
		case *ast.AssignStmt:
			if (x.Tok == token.ASSIGN || x.Tok == token.DEFINE) && len(x.Lhs) == len(x.Rhs) {
				for i, lhs := range x.Lhs {
					if v := a.varObject(unwrapParens(lhs), info); a.isLocalVar(v) && a.varObject(unwrapParens(x.Rhs[i]), info) == a.syms.guiVar {
						meta.guiVars[v] = true
					}
				}
			}
		case *ast.CallExpr:
			if a.isDetachedCallExpr(x, info) {
				return false
			}
			a.recordLocalDrain(x, info, &meta)
		}
		return true
	})
	return meta
}

func (a *guardAnalyzer) isDetachedCallExpr(call *ast.CallExpr, info *types.Info) bool {
	fn := a.directCalleeFunc(call.Fun, info)
	if isPkgFunc(fn, "time", "AfterFunc") {
		return true
	}
	if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
		if infoSel := info.Selections[sel]; infoSel != nil && fn != nil && fn.Name() == "Cleanup" && a.isTestingTB(infoSel.Recv()) {
			return true
		}
	}
	return false
}

func (a *guardAnalyzer) recordLocalDrain(call *ast.CallExpr, info *types.Info, meta *localSyncMeta) {
	fn := a.directCalleeFunc(call.Fun, info)
	if fn == nil {
		return
	}
	var v *types.Var
	switch {
	case fn == a.syms.drainPostedBatchFn || fn == a.syms.drainPostedMethod:
		if sel, ok := unwrapParens(call.Fun).(*ast.SelectorExpr); ok {
			if infoSel := info.Selections[sel]; infoSel != nil {
				if infoSel.Kind() == types.MethodExpr && len(call.Args) > 0 {
					v = a.varObject(unwrapParens(call.Args[0]), info)
				} else {
					v = a.varObject(unwrapParens(sel.X), info)
				}
			}
		}
	case fn == a.syms.drainAppQueueFn && len(call.Args) > 0:
		v = a.varObject(unwrapParens(call.Args[0]), info)
	}
	if a.isLocalVar(v) {
		meta.drained[v] = true
	}
}

func (a *guardAnalyzer) isLocalVar(v *types.Var) bool {
	return v != nil && !v.IsField() && v.Parent() != nil && !a.isPackageVar(v)
}

func (a *guardAnalyzer) enterBody(keyNode ast.Node, body *ast.BlockStmt, ctx *walkCtx) {
	if body == nil || ctx.depth > maxCallDepth {
		return
	}
	vk := visitKey{mode: ctx.mode, node: keyNode, envKey: ctx.env.digest(map[*lexEnv]bool{})}
	if a.active[vk] {
		return
	}
	if a.visited[vk] {
		ctx.rets = a.retCache[vk]
		return
	}
	a.visited[vk] = true
	a.active[vk] = true
	a.walkStmts(body.List, ctx)
	delete(a.active, vk)
	if len(ctx.rets) > 0 {
		a.retCache[vk] = ctx.rets
	}
}

func (a *guardAnalyzer) walkStmts(stmts []ast.Stmt, ctx *walkCtx) {
	for _, stmt := range stmts {
		a.walkStmt(stmt, ctx)
	}
}

func (a *guardAnalyzer) walkStmt(stmt ast.Stmt, ctx *walkCtx) {
	if stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		a.walkStmts(s.List, ctx)
	case *ast.ExprStmt:
		a.evalExpr(s.X, ctx)
	case *ast.DeclStmt:
		a.walkDeclStmt(s.Decl, ctx)
	case *ast.AssignStmt:
		a.walkAssignStmt(s, ctx)
	case *ast.ReturnStmt:
		a.walkReturnStmt(s, ctx)
	case *ast.DeferStmt:
		a.evalCall(s.Call, ctx)
	case *ast.GoStmt:
		// Evaluate fun and args on the caller goroutine; scan the spawned body independently.
		funB := a.evalExpr(s.Call.Fun, ctx)
		argVals := make([]binding, len(s.Call.Args))
		for i, arg := range s.Call.Args {
			argVals[i] = a.evalExpr(arg, ctx)
		}
		detached := walkCtx{mode: modeNone, info: ctx.info, env: ctx.env, depth: ctx.depth + 1}
		a.invokeResolvedCall(funB.funcs, s.Call.Pos(), argVals, &detached)
	case *ast.SendStmt:
		a.evalExpr(s.Chan, ctx)
		val := a.evalExpr(s.Value, ctx)
		if a.isNonGUIMainQueueSend(s, ctx.info) {
			a.invokeFuncs(val.funcs, s.Value.Pos(), walkCtx{
				mode:  modeBare,
				info:  ctx.info,
				env:   ctx.env,
				depth: ctx.depth + 1,
				chain: appendChain(ctx.chain, "nonGUIMainQueue"),
			})
		}
	case *ast.IfStmt:
		a.walkStmt(s.Init, ctx)
		a.evalExpr(s.Cond, ctx)
		a.walkStmt(s.Body, ctx)
		a.walkStmt(s.Else, ctx)
	case *ast.ForStmt:
		a.walkStmt(s.Init, ctx)
		a.evalExpr(s.Cond, ctx)
		a.walkStmt(s.Post, ctx)
		a.walkStmt(s.Body, ctx)
	case *ast.RangeStmt:
		a.evalExpr(s.X, ctx)
		a.walkStmt(s.Body, ctx)
	case *ast.SwitchStmt:
		a.walkStmt(s.Init, ctx)
		a.evalExpr(s.Tag, ctx)
		a.walkStmt(s.Body, ctx)
	case *ast.TypeSwitchStmt:
		a.walkStmt(s.Init, ctx)
		a.walkStmt(s.Assign, ctx)
		a.walkStmt(s.Body, ctx)
	case *ast.CaseClause:
		for _, e := range s.List {
			a.evalExpr(e, ctx)
		}
		a.walkStmts(s.Body, ctx)
	case *ast.SelectStmt:
		a.walkStmt(s.Body, ctx)
	case *ast.CommClause:
		a.walkStmt(s.Comm, ctx)
		a.walkStmts(s.Body, ctx)
	case *ast.LabeledStmt:
		a.walkStmt(s.Stmt, ctx)
	case *ast.IncDecStmt:
		a.evalExpr(s.X, ctx)
	}
}

func (a *guardAnalyzer) walkDeclStmt(decl ast.Decl, ctx *walkCtx) {
	gd, ok := decl.(*ast.GenDecl)
	if !ok {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range vs.Names {
			if i >= len(vs.Values) {
				break
			}
			b := a.evalExpr(vs.Values[i], ctx)
			if v, ok := ctx.info.Defs[name].(*types.Var); ok {
				b.varObj = v
				ctx.env.setLocal(v, b)
			}
		}
	}
}

func (a *guardAnalyzer) walkAssignStmt(s *ast.AssignStmt, ctx *walkCtx) {
	if s.Tok != token.ASSIGN && s.Tok != token.DEFINE {
		for _, lhs := range s.Lhs {
			a.evalExpr(lhs, ctx)
		}
		for _, rhs := range s.Rhs {
			a.evalExpr(rhs, ctx)
		}
		return
	}
	if len(s.Lhs) == len(s.Rhs) {
		for i, lhs := range s.Lhs {
			val := a.evalExpr(s.Rhs[i], ctx)
			a.assignLHS(lhs, s.Tok == token.DEFINE, val, ctx)
		}
		return
	}
	if len(s.Rhs) == 1 {
		if call, ok := unwrapParens(s.Rhs[0]).(*ast.CallExpr); ok {
			rets := a.evalCallReturns(call, ctx)
			for i, lhs := range s.Lhs {
				if i < len(rets) {
					a.assignLHS(lhs, s.Tok == token.DEFINE, rets[i], ctx)
				}
			}
			return
		}
	}
	for _, rhs := range s.Rhs {
		a.evalExpr(rhs, ctx)
	}
}

func (a *guardAnalyzer) assignLHS(lhs ast.Expr, isDefine bool, val binding, ctx *walkCtx) {
	lhs = unwrapParens(lhs)
	switch x := lhs.(type) {
	case *ast.Ident:
		var v *types.Var
		if isDefine {
			v, _ = ctx.info.Defs[x].(*types.Var)
		}
		if v == nil {
			v, _ = ctx.info.Uses[x].(*types.Var)
		}
		if v == nil {
			return
		}
		if a.isPackageVar(v) {
			a.pkgVars[v] = mergeBinding(a.pkgVars[v], val)
			return
		}
		val.varObj = v
		if isDefine && ctx.info.Defs[x] != nil {
			ctx.env.setLocal(v, val)
		} else {
			ctx.env.assign(v, val)
		}
	case *ast.SelectorExpr:
		if sel := ctx.info.Selections[x]; sel != nil && sel.Kind() == types.FieldVal {
			if fieldVar, ok := sel.Obj().(*types.Var); ok {
				a.assignFieldChain(x.X, fieldVar, val, ctx)
			}
		}
	}
}

func (a *guardAnalyzer) assignFieldChain(base ast.Expr, field *types.Var, val binding, ctx *walkCtx) {
	var path []*types.Var
	cur := unwrapParens(base)
	for {
		sel, ok := cur.(*ast.SelectorExpr)
		if !ok {
			break
		}
		infoSel := ctx.info.Selections[sel]
		if infoSel == nil || infoSel.Kind() != types.FieldVal {
			return
		}
		fv, ok := infoSel.Obj().(*types.Var)
		if !ok {
			return
		}
		path = append(path, fv)
		cur = unwrapParens(sel.X)
	}
	root := a.varObject(cur, ctx.info)
	if root == nil {
		return
	}
	var rootB binding
	if a.isPackageVar(root) {
		rootB = a.pkgVars[root]
	} else {
		rootB = ctx.env.lookup(root)
		rootB.varObj = root
	}
	update := binding{fields: map[*types.Var]binding{field: val}}
	for _, fv := range path {
		update = binding{fields: map[*types.Var]binding{fv: update}}
	}
	merged := mergeBinding(rootB, update)
	if a.isPackageVar(root) {
		a.pkgVars[root] = merged
	} else {
		ctx.env.assign(root, merged)
	}
}

func (a *guardAnalyzer) walkReturnStmt(s *ast.ReturnStmt, ctx *walkCtx) {
	for i, res := range s.Results {
		b := a.evalExpr(res, ctx)
		for len(ctx.rets) <= i {
			ctx.rets = append(ctx.rets, binding{})
		}
		ctx.rets[i] = mergeBinding(ctx.rets[i], b)
	}
}

func (a *guardAnalyzer) evalExpr(expr ast.Expr, ctx *walkCtx) binding {
	if expr == nil {
		return binding{}
	}
	switch x := unwrapParens(expr).(type) {
	case *ast.FuncLit:
		return binding{funcs: []funcVal{{kind: valLit, lit: x, env: ctx.env, info: ctx.info}}}
	case *ast.CallExpr:
		rets := a.evalCallReturns(x, ctx)
		if len(rets) > 0 {
			return rets[0]
		}
		return binding{}
	case *ast.Ident:
		return a.evalIdent(x, ctx)
	case *ast.SelectorExpr:
		return a.evalSelector(x, ctx)
	case *ast.CompositeLit:
		return a.evalCompositeLit(x, ctx)
	case *ast.UnaryExpr:
		return a.evalUnaryExpr(x, ctx)
	case *ast.TypeAssertExpr:
		b := a.evalExpr(x.X, ctx)
		if typ := a.concreteTypeOfExpr(x, ctx.info); typ != nil {
			b = appendUniqueType(b, typ)
		}
		return b
	case *ast.BinaryExpr:
		a.evalExpr(x.X, ctx)
		a.evalExpr(x.Y, ctx)
	case *ast.IndexExpr:
		a.evalExpr(x.X, ctx)
		a.evalExpr(x.Index, ctx)
	case *ast.SliceExpr:
		a.evalExpr(x.X, ctx)
		a.evalExpr(x.Low, ctx)
		a.evalExpr(x.High, ctx)
		a.evalExpr(x.Max, ctx)
	case *ast.StarExpr:
		a.evalExpr(x.X, ctx)
	case *ast.KeyValueExpr:
		a.evalExpr(x.Key, ctx)
		a.evalExpr(x.Value, ctx)
	}
	if typ := a.concreteTypeOfExpr(expr, ctx.info); typ != nil {
		return binding{types: []types.Type{typ}}
	}
	return binding{}
}

func (a *guardAnalyzer) evalIdent(id *ast.Ident, ctx *walkCtx) binding {
	obj := ctx.info.Uses[id]
	switch o := obj.(type) {
	case *types.Func:
		return binding{funcs: []funcVal{a.funcValForFunc(o, nil, nil, false, ctx.info)}}
	case *types.Var:
		var b binding
		if a.isPackageVar(o) {
			b = a.pkgVars[o]
		} else {
			b = ctx.env.lookup(o)
		}
		b.varObj = o
		if o == a.syms.guiVar {
			b.isGUI = true
		}
		if typ := a.concreteTypeOfExpr(id, ctx.info); typ != nil {
			b = appendUniqueType(b, typ)
		}
		return b
	}
	return binding{}
}

func (a *guardAnalyzer) evalSelector(selExpr *ast.SelectorExpr, ctx *walkCtx) binding {
	sel := ctx.info.Selections[selExpr]
	if sel == nil {
		if fn, ok := ctx.info.Uses[selExpr.Sel].(*types.Func); ok {
			return binding{funcs: []funcVal{a.funcValForFunc(fn, nil, nil, false, ctx.info)}}
		}
		if v, ok := ctx.info.Uses[selExpr.Sel].(*types.Var); ok && a.isPackageVar(v) {
			b := a.pkgVars[v]
			b.varObj = v
			return b
		}
		return binding{}
	}
	isME := sel.Kind() == types.MethodExpr
	var recvB binding
	if !isME {
		recvB = a.evalExpr(selExpr.X, ctx)
	}
	if sel.Kind() == types.FieldVal {
		if fieldVar, ok := sel.Obj().(*types.Var); ok {
			fb := recvB.fields[fieldVar]
			if typ := a.concreteTypeOfExpr(selExpr, ctx.info); typ != nil {
				fb = appendUniqueType(fb, typ)
			}
			return fb
		}
		return binding{}
	}
	fn, ok := sel.Obj().(*types.Func)
	if !ok {
		return binding{}
	}
	if kind, name := a.classifyForbiddenFunc(fn, sel.Recv()); kind != forbidNone {
		return binding{funcs: []funcVal{{kind: valForbidden, fn: fn, isMethodExpr: isME, forbid: kind, name: name, recvType: sel.Recv()}}}
	}
	if _, isIface := sel.Recv().Underlying().(*types.Interface); isIface && !isME {
		if impls := a.resolveConcreteMethodVals(recvB.types, fn.Name(), ctx.info); len(impls) > 0 {
			return binding{funcs: impls}
		}
	}
	return binding{funcs: []funcVal{a.funcValForFunc(fn, sel.Recv(), &recvB, isME, ctx.info)}}
}

func (a *guardAnalyzer) resolveConcreteMethodVals(concreteTypes []types.Type, methodName string, info *types.Info) []funcVal {
	var out []funcVal
	for _, typ := range concreteTypes {
		obj, _, _ := types.LookupFieldOrMethod(typ, false, a.syms.targetPkg, methodName)
		if obj == nil {
			obj, _, _ = types.LookupFieldOrMethod(typ, false, a.analyzedPkg, methodName)
		}
		fn, ok := obj.(*types.Func)
		if !ok {
			continue
		}
		out = append(out, a.funcValForFunc(fn, typ, nil, false, info))
	}
	return out
}

func (a *guardAnalyzer) evalCompositeLit(lit *ast.CompositeLit, ctx *walkCtx) binding {
	b := binding{}
	if typ := a.concreteTypeOfExpr(lit, ctx.info); typ != nil {
		b = appendUniqueType(b, typ)
	}
	tv, ok := ctx.info.Types[lit]
	if !ok || tv.Type == nil {
		for _, el := range lit.Elts {
			a.evalExpr(el, ctx)
		}
		return b
	}
	st, ok := tv.Type.Underlying().(*types.Struct)
	if !ok {
		for _, el := range lit.Elts {
			a.evalExpr(el, ctx)
		}
		return b
	}
	b.fields = map[*types.Var]binding{}
	for i, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			val := a.evalExpr(kv.Value, ctx)
			if keyID, ok := kv.Key.(*ast.Ident); ok {
				if fv, ok := ctx.info.Uses[keyID].(*types.Var); ok {
					b.fields[fv] = mergeBinding(b.fields[fv], val)
				}
			}
			continue
		}
		val := a.evalExpr(el, ctx)
		if i < st.NumFields() {
			fv := st.Field(i)
			b.fields[fv] = mergeBinding(b.fields[fv], val)
		}
	}
	return b
}

func (a *guardAnalyzer) evalUnaryExpr(u *ast.UnaryExpr, ctx *walkCtx) binding {
	inner := a.evalExpr(u.X, ctx)
	if u.Op == token.AND {
		typ := a.concreteTypeOfExpr(u, ctx.info)
		if typ != nil {
			inner = appendUniqueType(inner, typ)
		}
		if a.isAtomicBoolAddr(u, ctx.info) {
			if a.isDeadVarAddr(u, ctx.info, true) {
				inner.hasIsolatedDead = true
			} else {
				inner.hasNonIsolatedDead = true
			}
		}
	}
	return inner
}

func (a *guardAnalyzer) isAtomicBoolAddr(u *ast.UnaryExpr, info *types.Info) bool {
	id, ok := unwrapParens(u.X).(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := info.Uses[id].(*types.Var)
	if !ok {
		return false
	}
	named, ok := types.Unalias(v.Type()).(*types.Named)
	return ok && named.Obj() != nil && named.Obj().Pkg() != nil &&
		named.Obj().Pkg().Path() == "sync/atomic" && named.Obj().Name() == "Bool"
}

func (a *guardAnalyzer) isDeadVarAddr(u *ast.UnaryExpr, info *types.Info, wantLocal bool) bool {
	if !a.isAtomicBoolAddr(u, info) {
		return false
	}
	id, ok := unwrapParens(u.X).(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := info.Uses[id].(*types.Var)
	if !ok {
		return false
	}
	isLocal := v != a.syms.mainPumpDeadVar && a.isLocalVar(v)
	if wantLocal {
		return isLocal
	}
	return !isLocal
}

func (a *guardAnalyzer) evalCall(call *ast.CallExpr, ctx *walkCtx) {
	_ = a.evalCallReturns(call, ctx)
}

func (a *guardAnalyzer) evalCallReturns(call *ast.CallExpr, ctx *walkCtx) []binding {
	funB := a.evalExpr(call.Fun, ctx)
	argVals := make([]binding, len(call.Args))
	for i, arg := range call.Args {
		argVals[i] = a.evalExpr(arg, ctx)
	}
	return a.invokeResolvedCall(funB.funcs, call.Pos(), argVals, ctx)
}

func (a *guardAnalyzer) invokeResolvedCall(funcs []funcVal, pos token.Pos, args []binding, ctx *walkCtx) []binding {
	var mergedRets []binding
	for _, fv := range funcs {
		if a.handleSpecialCall(fv, pos, args, ctx) {
			continue
		}
		for i, r := range a.invokeFuncVal(fv, pos, args, *ctx) {
			for len(mergedRets) <= i {
				mergedRets = append(mergedRets, binding{})
			}
			mergedRets[i] = mergeBinding(mergedRets[i], r)
		}
	}
	return mergedRets
}

func (a *guardAnalyzer) handleSpecialCall(fv funcVal, pos token.Pos, args []binding, ctx *walkCtx) bool {
	if isPkgFunc(fv.fn, "time", "AfterFunc") && len(args) > 1 {
		a.invokeFuncs(args[1].funcs, pos, walkCtx{mode: modeNone, info: ctx.info, env: ctx.env, depth: ctx.depth + 1})
		return true
	}
	if fv.fn != nil && fv.fn.Name() == "Cleanup" && a.isTestingTB(fv.recvType) {
		idx := methodArgIdx(fv.isMethodExpr)
		if idx < len(args) {
			a.invokeFuncs(args[idx].funcs, pos, walkCtx{mode: modeNone, info: ctx.info, env: ctx.env, depth: ctx.depth + 1})
		}
		return true
	}
	if fv.fn != nil && (fv.fn.Name() == "Run" || fv.fn.Name() == "Fuzz") && a.isTestingTB(fv.recvType) {
		idx := methodArgIdx(fv.isMethodExpr) + 1
		if fv.fn.Name() == "Fuzz" {
			idx = methodArgIdx(fv.isMethodExpr)
		}
		if idx < len(args) {
			a.invokeFuncs(args[idx].funcs, pos, walkCtx{mode: modeNone, info: ctx.info, env: ctx.env, depth: ctx.depth + 1})
		}
		return true
	}
	if idx, ok := stdlibSyncCallbackArg(fv); ok && idx < len(args) {
		a.invokeFuncs(args[idx].funcs, pos, *ctx)
		return true
	}

	ek, recvIdx, fnIdx, deadIdx := a.classifyEntry(fv)
	if ek == entryNone {
		return false
	}
	if fnIdx >= len(args) {
		return true
	}
	mode := modeBare
	switch ek {
	case entryGuarded:
		mode = modeGuarded
	case entryDispatchMain:
		if deadIdx < len(args) && args[deadIdx].isolatedDead() &&
			(len(args) <= 2 || !a.enqueueMayHitMain(args[2])) {
			a.invokeFuncs(args[fnIdx].funcs, pos, walkCtx{mode: modeNone, info: ctx.info, env: ctx.env, depth: ctx.depth + 1})
			return true
		}
		mode = modeGuarded
	case entryPost:
		var recvIsGUI bool
		var recvVar *types.Var
		if recvIdx >= 0 && recvIdx < len(args) {
			recvIsGUI = args[recvIdx].isGUI
			recvVar = args[recvIdx].varObj
		} else {
			recvIsGUI = fv.recvIsGUI
			recvVar = fv.recvVar
		}
		if !ctx.mode.inMain() && !recvIsGUI && recvVar != nil && !ctx.syncMeta.guiVars[recvVar] && ctx.syncMeta.drained[recvVar] {
			mode = modeSyncPost
		}
	}

	next := walkCtx{
		mode:  mode,
		info:  ctx.info,
		env:   ctx.env,
		depth: ctx.depth + 1,
		chain: appendChain(ctx.chain, entryLabel(fv, ek)),
	}
	if mode == modeSyncPost {
		next.syncMeta = ctx.syncMeta
	}
	a.invokeFuncs(args[fnIdx].funcs, pos, next)
	return true
}

func stdlibSyncCallbackArg(fv funcVal) (int, bool) {
	if fv.fn == nil || fv.fn.Pkg() == nil {
		return -1, false
	}
	switch fv.fn.Pkg().Path() {
	case "testing":
		if fv.fn.Name() == "AllocsPerRun" {
			return 1, true
		}
	case "sync":
		if fv.fn.Name() == "Do" {
			return methodArgIdx(fv.isMethodExpr), true
		}
	case "slices":
		switch fv.fn.Name() {
		case "ContainsFunc", "IndexFunc", "DeleteFunc", "SortFunc":
			return 1, true
		}
	case "sort":
		if fv.fn.Name() == "Slice" || fv.fn.Name() == "SliceStable" {
			return 1, true
		}
	}
	return -1, false
}

func (a *guardAnalyzer) classifyEntry(fv funcVal) (kind entryKind, recvIdx, fnIdx, deadIdx int) {
	if fv.fn == nil {
		return entryNone, -1, -1, -1
	}
	switch fv.fn {
	case a.syms.onMainFn, a.syms.onAnyMainFn:
		return entryGuarded, -1, 1, -1
	case a.syms.dispatchMainFn:
		return entryDispatchMain, -1, 6, 1
	case a.syms.whenMenuOpensFn:
		return entryBare, -1, 1, -1
	case a.syms.postMethod, a.syms.platformPostMethod:
		if fv.isMethodExpr {
			return entryPost, 0, 1, -1
		}
		return entryPost, -1, 0, -1
	case a.syms.runMethod, a.syms.platformRunMethod:
		return entryBare, -1, methodArgIdx(fv.isMethodExpr), -1
	}
	if a.isPlatformMethod(fv.recvType, fv.fn, "Post") {
		if fv.isMethodExpr {
			return entryPost, 0, 1, -1
		}
		return entryPost, -1, 0, -1
	}
	if a.isPlatformMethod(fv.recvType, fv.fn, "Run") {
		return entryBare, -1, methodArgIdx(fv.isMethodExpr), -1
	}
	return entryNone, -1, -1, -1
}

func entryLabel(fv funcVal, ek entryKind) string {
	if ek == entryPost {
		return "Post"
	}
	if fv.fn != nil {
		return fv.fn.Name()
	}
	return ek.String()
}

func (ek entryKind) String() string {
	switch ek {
	case entryGuarded, entryDispatchMain:
		return "guarded"
	case entryBare, entryPost:
		return "bare"
	default:
		return "none"
	}
}

func (a *guardAnalyzer) enqueueMayHitMain(enq binding) bool {
	seen := map[ast.Node]bool{}
	for _, fv := range enq.funcs {
		if a.enqueueFuncHitsMain(fv, seen) {
			return true
		}
	}
	return false
}

func (a *guardAnalyzer) enqueueFuncHitsMain(fv funcVal, seen map[ast.Node]bool) bool {
	if fv.fn == a.syms.postMethod || fv.fn == a.syms.platformPostMethod || a.isPlatformMethod(fv.recvType, fv.fn, "Post") {
		return fv.recvIsGUI || fv.recvVar == nil
	}
	if fv.fn == a.syms.whenMenuOpensFn || fv.fn == a.syms.runMethod || fv.fn == a.syms.platformRunMethod {
		return true
	}
	var body *ast.BlockStmt
	var info *types.Info
	var key ast.Node
	switch fv.kind {
	case valLit:
		body, info, key = fv.lit.Body, fv.info, fv.lit
	case valDecl:
		body, info, key = fv.decl.Body, fv.info, fv.decl
	default:
		return false
	}
	if body == nil || seen[key] {
		return false
	}
	seen[key] = true
	hit := false
	ast.Inspect(body, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.SendStmt:
			if a.isNonGUIMainQueueSend(x, info) {
				hit = true
				return false
			}
		case *ast.CallExpr:
			sel, ok := unwrapParens(x.Fun).(*ast.SelectorExpr)
			if !ok {
				return true
			}
			infoSel := info.Selections[sel]
			if infoSel == nil {
				return true
			}
			fn, ok := infoSel.Obj().(*types.Func)
			if !ok || (fn != a.syms.postMethod && fn != a.syms.platformPostMethod && !a.isPlatformMethod(infoSel.Recv(), fn, "Post")) {
				return true
			}
			if a.varObject(unwrapParens(sel.X), info) == a.syms.guiVar {
				hit = true
				return false
			}
		}
		return true
	})
	return hit
}

func (a *guardAnalyzer) invokeFuncs(funcs []funcVal, pos token.Pos, ctx walkCtx) {
	for _, fv := range funcs {
		_ = a.invokeFuncVal(fv, pos, nil, ctx)
	}
}

func (a *guardAnalyzer) invokeFuncVal(fv funcVal, pos token.Pos, args []binding, ctx walkCtx) []binding {
	if ctx.depth > maxCallDepth {
		return nil
	}
	switch fv.kind {
	case valForbidden:
		if ctx.mode.forbids(fv.forbid) {
			a.recordViolation(pos, ctx.mode, fv.name, fv.forbid, ctx.chain)
		}
		return nil
	case valFunc:
		if kind, name := a.classifyForbiddenFunc(fv.fn, fv.recvType); kind != forbidNone {
			if ctx.mode.forbids(kind) {
				a.recordViolation(pos, ctx.mode, name, kind, ctx.chain)
			}
		}
		return nil
	case valDecl:
		if fv.decl == nil || fv.decl.Body == nil || a.isEntryPrimitiveDecl(fv.decl) {
			return nil
		}
		info := fv.info
		if info == nil {
			info = a.info
		}
		env := newLexEnv(nil)
		a.bindParams(env, fv.decl.Type.Params, info, args, methodArgIdx(fv.isMethodExpr))
		next := walkCtx{
			mode:     ctx.mode,
			info:     info,
			env:      env,
			syncMeta: a.collectLocalSyncMeta(fv.decl.Body, info),
			depth:    ctx.depth + 1,
			chain:    appendChain(ctx.chain, fv.decl.Name.Name),
		}
		a.enterBody(fv.decl, fv.decl.Body, &next)
		return next.rets
	case valLit:
		if fv.lit == nil || fv.lit.Body == nil {
			return nil
		}
		info := fv.info
		if info == nil {
			info = ctx.info
		}
		// Inherit the closure's captured lexical environment (P1-3).
		env := newLexEnv(fv.env)
		a.bindParams(env, fv.lit.Type.Params, info, args, 0)
		next := walkCtx{
			mode:     ctx.mode,
			info:     info,
			env:      env,
			syncMeta: a.collectLocalSyncMeta(fv.lit.Body, info),
			depth:    ctx.depth + 1,
			chain:    ctx.chain,
		}
		if ctx.mode == modeSyncPost {
			next.syncMeta.drained = maps.Clone(ctx.syncMeta.drained)
			next.syncMeta.guiVars = maps.Clone(ctx.syncMeta.guiVars)
		}
		a.enterBody(fv.lit, fv.lit.Body, &next)
		return next.rets
	default:
		return nil
	}
}

func (a *guardAnalyzer) bindParams(env *lexEnv, params *ast.FieldList, info *types.Info, args []binding, offset int) {
	if params == nil || len(args) <= offset {
		return
	}
	idx := offset
	for _, field := range params.List {
		for _, name := range field.Names {
			if idx >= len(args) {
				return
			}
			if v, ok := info.Defs[name].(*types.Var); ok {
				b := args[idx]
				b.varObj = v
				env.setLocal(v, b)
			}
			idx++
		}
	}
}

func (a *guardAnalyzer) funcValForFunc(fn *types.Func, recvType types.Type, recvB *binding, isMethodExpr bool, info *types.Info) funcVal {
	if kind, name := a.classifyForbiddenFunc(fn, recvType); kind != forbidNone {
		return funcVal{kind: valForbidden, fn: fn, isMethodExpr: isMethodExpr, forbid: kind, name: name, recvType: recvType}
	}
	var recvVar *types.Var
	var recvIsGUI bool
	if recvB != nil {
		recvVar = recvB.varObj
		recvIsGUI = recvB.isGUI
	}
	if decl := a.funcDecls[fn]; decl != nil {
		di := a.declInfos[decl]
		if di == nil {
			di = info
		}
		return funcVal{kind: valDecl, fn: fn, decl: decl, info: di, isMethodExpr: isMethodExpr, recvVar: recvVar, recvIsGUI: recvIsGUI, recvType: recvType}
	}
	return funcVal{kind: valFunc, fn: fn, info: info, isMethodExpr: isMethodExpr, recvVar: recvVar, recvIsGUI: recvIsGUI, recvType: recvType}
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

func (a *guardAnalyzer) isPlatformMethod(recv types.Type, fn *types.Func, name string) bool {
	if fn == nil || fn.Name() != name || a.syms.platformIface == nil || recv == nil {
		return false
	}
	return types.Implements(recv, a.syms.platformIface) || types.Implements(types.NewPointer(recv), a.syms.platformIface)
}

func (a *guardAnalyzer) isNonGUIMainQueueSend(stmt *ast.SendStmt, info *types.Info) bool {
	return a.syms.nonGUIMainQueueVar != nil && a.varObject(unwrapParens(stmt.Chan), info) == a.syms.nonGUIMainQueueVar
}

func (a *guardAnalyzer) directCalleeFunc(fun ast.Expr, info *types.Info) *types.Func {
	switch x := unwrapParens(fun).(type) {
	case *ast.Ident:
		fn, _ := info.Uses[x].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		if sel := info.Selections[x]; sel != nil {
			fn, _ := sel.Obj().(*types.Func)
			return fn
		}
		fn, _ := info.Uses[x.Sel].(*types.Func)
		return fn
	default:
		return nil
	}
}

func (a *guardAnalyzer) concreteTypeOfExpr(expr ast.Expr, info *types.Info) types.Type {
	tv, ok := info.Types[unwrapParens(expr)]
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

func (a *guardAnalyzer) varObject(expr ast.Expr, info *types.Info) *types.Var {
	id, ok := expr.(*ast.Ident)
	if !ok {
		return nil
	}
	v, _ := info.Uses[id].(*types.Var)
	return v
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

func isPkgFunc(fn *types.Func, pkgPath, name string) bool {
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == pkgPath && fn.Name() == name
}

func methodArgIdx(isMethodExpr bool) int {
	if isMethodExpr {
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
func (a *app) readPasteboard(read func())   { withPool(read) }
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
func withPool(fn func())                    { fn() }
func drainAppQueue(a *app)                  {}
func dispatchMain(tb testing.TB, dead *atomic.Bool, enqueue func(func()), timeout time.Duration, checkHidden bool, label string, fn func()) {
}
func ExportedOnMain(t *testing.T, fn func()) { onMain(t, fn) }
`

var wantLineRe = regexp.MustCompile(`//\s*want:\s*(.+)$`)

type wantKey struct {
	file string
	line int
	mode string
	kind string
}

func parseWantAnnotations(t *testing.T, files map[string]string) map[wantKey]int {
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
	return want
}

func assertAnnotatedViolations(t *testing.T, files map[string]string, got []violation) {
	t.Helper()
	want := parseWantAnnotations(t, files)
	actual := map[wantKey]int{}
	for _, v := range got {
		k := wantKey{file: v.pos.Filename, line: v.pos.Line, mode: v.mode.String(), kind: v.kind.String()}
		actual[k]++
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
	return newGuardAnalyzer(fs, pkg, info, syms, files).run()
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
	harness, err := parser.ParseFile(fs, "harness_test.go", syntheticHarnessSrc, 0)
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
	xa := newGuardAnalyzer(fs, xpkg, xinfo, xsyms, []*ast.File{xf})
	xa.importDecls([]*ast.File{harness}, info)
	return xa.run()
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
	// Verify snapshot isolation: mutating returned map must not poison cache.
	delete(larger, "log")
	again := loadExportMap(t, nil, []string{"log"})
	if again["log"] == "" {
		t.Fatal("caller mutation poisoned cached export map")
	}
}

func TestMainThreadGuardSynthetic(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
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
		rt.Goexit() // want: guarded goexit
		Goexit() // want: guarded goexit
		mt.Fatal("a") // want: guarded tb-abort
		tb.Fatalf("b") // want: guarded tb-abort
		t.FailNow() // want: guarded tb-abort
		t.Skip("c") // want: guarded tb-abort
		t.Skipf("d") // want: guarded tb-abort
		t.SkipNow() // want: guarded tb-abort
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
			name: "IndirectVarFieldInstanceIsolationAndMethodExpr",
			files: map[string]string{
				"a_test.go": `package darwin
import (
	"testing"
	"github.com/linuxsong/ambi/internal/platform"
)

type runner interface{ run() }
type badRunner struct{ t *testing.T }
func (b *badRunner) run() { b.t.Fatal("iface-bad") } // want: guarded tb-abort
type altBadRunner struct{ t *testing.T }
func (b *altBadRunner) run() { b.t.Fatal("alt-iface-bad") } // want: guarded tb-abort
type goodRunner struct{ t *testing.T }
func (g *goodRunner) run() { g.t.Error("iface-ok") }

type holder struct{ cb func() }

func wrapAlias(cb func()) {
	local := cb
	local()
}

func TestIndirect(t *testing.T, p platform.Platform) {
	fn := func() { t.Fatal("var-fn") } // want: guarded tb-abort
	onMain(t, fn)

	// Per-instance struct field isolation: bad instance does not taint clean instance.
	var badHolder holder
	badHolder.cb = func() { t.Fatalf("field-bad") } // want: guarded tb-abort
	onAnyMain(t, badHolder.cb)

	cleanHolder := holder{cb: func() { t.Error("field-clean") }}
	onMain(t, cleanHolder.cb)

	var fatalVal = t.Fatal
	onMain(t, func() { fatalVal("method-val") }) // want: guarded tb-abort

	onMain(t, func() { (*testing.T).Fatalf(t, "method-expr") }) // want: guarded tb-abort

	post := gui.Post
	aliasPost := post
	aliasPost(func() { t.Fatal("indirect-gui-post") }) // want: bare tb-abort

	postExpr := (*app).Post
	postExpr(gui, func() { t.Fatal("method-expr-gui-post") }) // want: bare tb-abort

	pPost := p.Post
	pPost(func() { t.Fatal("iface-platform-post") }) // want: bare tb-abort

	pRunExpr := platform.Platform.Run
	pRunExpr(p, func() { mainFail("iface-platform-run-expr") }) // want: bare mainfail

	// Interface calls resolve per-variable concrete types without CHA pollution.
	var rBad runner = &badRunner{t: t}
	onMain(t, rBad.run)
	var rGood runner = &goodRunner{t: t}
	onMain(t, rGood.run)

	onMain(t, func() {
		wrapAlias(func() { t.Fatal("param-local-alias") }) // want: guarded tb-abort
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
	deferredOrig = func() { t.Fatal("reverse-order-alias") } // want: guarded tb-abort
	deferredRunnerAlias = deferredRunnerOrig
	deferredRunnerOrig = &altBadRunner{t: t}
}
`,
			},
		},
		{
			name: "CrossFileHelpersClosureCaptureAndNestedRecursion",
			files: map[string]string{
				"a_test.go": `package darwin
import "testing"

func runWith(cb func()) { cb() }
func runWithDefer(cb func()) {
	defer func() { cb() }()
}
func runWithPool(cb func()) {
	withPool(func() { cb() })
}

func TestCrossFile(t *testing.T) {
	runWith(func() { t.Fatal("outside-ok") })
	onMain(t, func() {
		runWith(func() { t.Error("inside-ok") })
		runWith(func() { t.Fatal("inside-bad") }) // want: guarded tb-abort
		runWith(func() {
			runWith(func() { t.Fatal("nested-runwith-bad") }) // want: guarded tb-abort
		})
		runWithDefer(func() { t.Fatal("defer-capture-bad") }) // want: guarded tb-abort
		runWithPool(func() { t.Fatal("pool-capture-bad") }) // want: guarded tb-abort
		stepOne(t)
		ping(t, 2, false)
		ping(t, 2, true)
	})
}
`,
				"b_test.go": `package darwin
import "testing"

func stepOne(t *testing.T) { stepTwo(t) }
func stepTwo(t *testing.T) { t.Skipf("cross-file") } // want: guarded tb-abort

func ping(t *testing.T, n int, fail bool) {
	if n <= 0 {
		if fail {
			t.Fatal("mutual-rec") // want: guarded tb-abort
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
		},
		{
			name: "FactoryEvalVsExecAndControlFlow",
			files: map[string]string{
				"case_test.go": `package darwin
import (
	"testing"
	"time"
)

func makeWork(t *testing.T) func() {
	t.Fatal("factory-eval-ok")
	return func() {
		t.Fatal("factory-exec-bad") // want: guarded tb-abort
	}
}

func mustValue(t *testing.T) func() {
	t.Fatal("arg-eval-on-main") // want: guarded tb-abort
	return func() {}
}

var _ = func() int {
	gui.Post(func() { mainFail("pkg-init-bad") }) // want: bare mainfail
	return 0
}()

func TestControlFlow(t *testing.T) {
	onMain(t, makeWork(t))

	onMain(t, func() {
		defer func() { t.Fatal("defer-bad") }() // want: guarded tb-abort
		defer t.FailNow() // want: guarded tb-abort
		go func() { t.Fatal("go-ok") }()
		go func() {
			onMain(t, func() { t.Fatal("nested-in-go-bad") }) // want: guarded tb-abort
		}()
		go mustValue(t)()
		t.Cleanup(func() { t.Fatal("cleanup-ok") })
		time.AfterFunc(0, func() { t.Fatal("timer-ok") })
		allocs := testing.AllocsPerRun
		_ = allocs(1, func() { t.Fatal("allocs-alias-bad") }) // want: guarded tb-abort
		withPool(func() { t.Skip("pool-bad") }) // want: guarded tb-abort
		gui.readPasteboard(func() { t.FailNow() }) // want: guarded tb-abort
	})
}
`,
			},
		},
		{
			name: "EntryModesThinWrappersSyncPostAndIsolatedDead",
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
	dispatchMain(t, &dead, gui.Post, 0, false, "iso-gui-enqueue", func() {
		runtime.Goexit() // want: guarded goexit
	})
	dispatchMain(t, &dead, func(w func()) { nonGUIMainQueue <- w }, 0, false, "iso-queue-enqueue", func() {
		t.Fatal("iso-queue-bad") // want: guarded tb-abort
	})

	runWrapped := func(d *atomic.Bool, fn func()) {
		dispatchMain(t, d, func(func()) {}, 0, false, "wrapped", fn)
	}
	runWrapped(&dead, func() { runtime.Goexit() })
	runWrapped(&mainPumpDead, func() {
		mainFail("wrapped-live-mf-ok")
		t.Fatal("wrapped-live-bad") // want: guarded tb-abort
	})

	aliasedDead := &mainPumpDead
	dispatchMain(t, aliasedDead, func(func()) {}, 0, false, "aliased-dead", func() {
		t.Fatal("aliased-dead-bad") // want: guarded tb-abort
	})
	onMain(t, func() {
		dispatchMain(t, &dead, func(func()) {}, 0, false, "iso-nested", func() {
			runtime.Goexit()
		})
	})

	gui.Post(func() {
		mainFail("bare-post-mf") // want: bare mainfail
		t.Fatal("bare-post-fatal") // want: bare tb-abort
	})
	p.Post(func() {
		mainFatalf("plat-post-mf") // want: bare mainfail
	})
	gui.Run(func() {
		t.Fatal("run-fatal") // want: bare tb-abort
	})
	p.Run(func() {
		mainFail("plat-run-mf") // want: bare mainfail
	})
	whenMenuOpens(1, func() {
		t.Fatal("menu-fatal") // want: bare tb-abort
	})
	nonGUIMainQueue <- func() {
		mainFail("queue-mf") // want: bare mainfail
	}

	// Valid sync-post exemptions allow t.Fatal* but still reject mainFail*.
	a := &app{}
	a.Post(func() {
		a.Post(func() { t.Fatal("nested-sync-ok") })
		t.Fatal("sync-ok")
		mainFail("sync-mf-bad") // want: sync-post mainfail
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
	alias.Post(func() { t.Fatal("alias-gui-bad") }) // want: bare tb-abort
	alias.drainPosted()

	undrained := &app{}
	undrained.Post(func() { t.Fatal("undrained-bad") }) // want: bare tb-abort

	onMain(t, func() {
		local := &app{}
		local.Post(func() { t.Fatal("in-main-bad") }) // want: bare tb-abort
		local.drainPosted()
	})

	mainDrained := &app{}
	mainDrained.Post(func() { t.Fatal("drained-on-main-bad") }) // want: bare tb-abort
	onMain(t, func() {
		mainDrained.drainPosted()
	})

	crossSub := &app{}
	t.Run("post", func(t *testing.T) {
		crossSub.Post(func() { t.Fatal("cross-funclit-bad") }) // want: bare tb-abort
	})
	t.Run("drain", func(t *testing.T) {
		crossSub.drainPosted()
	})

	s := struct{ app *app }{app: &app{}}
	s.app.Post(func() { t.Fatal("struct-field-app-bad") }) // want: bare tb-abort
	s.app.drainPosted()

	goDetached := &app{}
	goDetached.Post(func() { t.Fatal("go-drain-does-not-exempt") }) // want: bare tb-abort
	go func() {
		goDetached.drainPosted()
	}()

	go func() {
		own := &app{}
		own.Post(func() {
			t.Fatal("own-goroutine-sync-ok")
			mainFail("own-goroutine-sync-mf-bad") // want: sync-post mainfail
		})
		own.drainPosted()
	}()
}
`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkSynthetic(t, tc.files)
			assertAnnotatedViolations(t, tc.files, got)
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
	p.Post(func() {
		t.Fatal("xtest-bare-post") // want: bare tb-abort
	})
	darwin.ExportedOnMain(t, func() {
		t.Fatal("xtest-wrapped-guarded") // want: guarded tb-abort
	})
}
`,
		}
		got := checkSyntheticWithXTest(t, files["ext_test.go"])
		assertAnnotatedViolations(t, files, got)
	})
}
