package darwin

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type parsedTestFile struct {
	name string
	src  string
}

type guardViolation struct {
	file  string
	line  int
	entry string
	kind  string
	chain string
}

func (v guardViolation) String() string {
	loc := fmt.Sprintf("%s:%d", v.file, v.line)
	if v.chain != "" {
		return fmt.Sprintf("%s: %s inside %s closure (%s)", loc, v.kind, v.entry, v.chain)
	}
	return fmt.Sprintf("%s: %s inside %s closure", loc, v.kind, v.entry)
}

type guardFileInfo struct {
	name             string
	file             *ast.File
	testingAliases   map[string]bool
	testingDotImport bool
	runtimeAliases   map[string]bool
	runtimeDotImport bool
}

type guardFuncInfo struct {
	file *guardFileInfo
	decl *ast.FuncDecl
}

type guardFuncVarInfo struct {
	file *guardFileInfo
	lit  *ast.FuncLit
}

type guardVisitKey struct {
	fileName string
	pos      token.Pos
	bare     bool
}

type guardScope struct {
	file          *guardFileInfo
	testingVars   map[string]bool
	mainFailMask  map[string]bool
	localFuncLits map[string][]*ast.FuncLit
	localFuncRefs map[string][]string
}

func (s *guardScope) clone() *guardScope {
	return &guardScope{
		file:          s.file,
		testingVars:   cloneBoolMap(s.testingVars),
		mainFailMask:  cloneBoolMap(s.mainFailMask),
		localFuncLits: cloneFuncLitMap(s.localFuncLits),
		localFuncRefs: cloneStringSliceMap(s.localFuncRefs),
	}
}

func cloneBoolMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in))
	maps.Copy(out, in)
	return out
}

func cloneFuncLitMap(in map[string][]*ast.FuncLit) map[string][]*ast.FuncLit {
	out := make(map[string][]*ast.FuncLit, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

func cloneStringSliceMap(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

type guardScanner struct {
	fset         *token.FileSet
	files        []*guardFileInfo
	topFuncs     map[string][]guardFuncInfo
	topFuncVars  map[string][]guardFuncVarInfo
	topFuncRefs  map[string][]string
	violations   []guardViolation
	seenViolated map[string]bool
}

func scanMainThreadClosures(inputs []parsedTestFile) ([]guardViolation, error) {
	s := &guardScanner{
		fset:         token.NewFileSet(),
		topFuncs:     make(map[string][]guardFuncInfo),
		topFuncVars:  make(map[string][]guardFuncVarInfo),
		topFuncRefs:  make(map[string][]string),
		seenViolated: make(map[string]bool),
	}
	for _, in := range inputs {
		f, err := parser.ParseFile(s.fset, in.name, in.src, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", in.name, err)
		}
		info := newGuardFileInfo(in.name, f)
		s.files = append(s.files, info)
		s.indexTopLevel(info)
	}
	for _, fi := range s.files {
		s.scanFile(fi)
	}
	return s.violations, nil
}

func newGuardFileInfo(name string, f *ast.File) *guardFileInfo {
	info := &guardFileInfo{
		name:           name,
		file:           f,
		testingAliases: make(map[string]bool),
		runtimeAliases: make(map[string]bool),
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		switch path {
		case "testing":
			recordImportAlias(imp.Name, "testing", info.testingAliases, &info.testingDotImport)
		case "runtime":
			recordImportAlias(imp.Name, "runtime", info.runtimeAliases, &info.runtimeDotImport)
		}
	}
	return info
}

func recordImportAlias(name *ast.Ident, defaultName string, aliases map[string]bool, dot *bool) {
	if name == nil {
		aliases[defaultName] = true
		return
	}
	switch name.Name {
	case "_":
	case ".":
		*dot = true
	default:
		aliases[name.Name] = true
	}
}

func (s *guardScanner) indexTopLevel(fi *guardFileInfo) {
	for _, decl := range fi.file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Body != nil {
				s.topFuncs[d.Name.Name] = append(s.topFuncs[d.Name.Name], guardFuncInfo{file: fi, decl: d})
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, ident := range vs.Names {
					if i >= len(vs.Values) || ident.Name == "_" {
						continue
					}
					switch val := vs.Values[i].(type) {
					case *ast.FuncLit:
						s.topFuncVars[ident.Name] = append(s.topFuncVars[ident.Name], guardFuncVarInfo{file: fi, lit: val})
					case *ast.Ident:
						s.topFuncRefs[ident.Name] = append(s.topFuncRefs[ident.Name], val.Name)
					}
				}
			}
		}
	}
}

func (s *guardScanner) scanFile(fi *guardFileInfo) {
	for _, decl := range fi.file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		allowSyncPost := bodyCallsDrainPostedBatch(fn.Body)
		scope := &guardScope{
			file:          fi,
			testingVars:   make(map[string]bool),
			mainFailMask:  make(map[string]bool),
			localFuncLits: make(map[string][]*ast.FuncLit),
			localFuncRefs: make(map[string][]string),
		}
		scope.applyFieldList(fn.Recv)
		scope.applyFieldList(fn.Type.Params)
		scope.applyFieldList(fn.Type.Results)
		s.collectBodyBindings(scope, fn.Body)
		s.scanEntriesInNode(scope, fn.Body, allowSyncPost)
	}
}

func bodyCallsDrainPostedBatch(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if ok && sel.Sel.Name == "drainPostedBatch" {
			found = true
			return false
		}
		return true
	})
	return found
}

func (s *guardScanner) scanEntriesInNode(scope *guardScope, root ast.Node, allowSyncPost bool) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if entry, bare, arg, ok := classifyDispatchCall(node, allowSyncPost); ok {
				s.scanEntryArg(scope, arg, entry, bare)
			}
		case *ast.SendStmt:
			if id, ok := node.Chan.(*ast.Ident); ok && id.Name == "nonGUIMainQueue" {
				s.scanEntryArg(scope, node.Value, "nonGUIMainQueue", true)
			}
		}
		return true
	})
}

func classifyDispatchCall(call *ast.CallExpr, allowSyncPost bool) (entry string, bare bool, arg ast.Expr, ok bool) {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if (fun.Name == "onMain" || fun.Name == "onAnyMain") && len(call.Args) == 2 {
			return fun.Name, false, call.Args[1], true
		}
		if fun.Name == "whenMenuOpens" && len(call.Args) == 2 {
			return "whenMenuOpens", true, call.Args[1], true
		}
	case *ast.SelectorExpr:
		if fun.Sel.Name == "Post" && len(call.Args) == 1 && !allowSyncPost {
			return "Post", true, call.Args[0], true
		}
	}
	return "", false, nil, false
}

func (s *guardScanner) scanEntryArg(scope *guardScope, arg ast.Expr, entry string, bare bool) {
	visited := make(map[guardVisitKey]bool)
	switch expr := arg.(type) {
	case *ast.FuncLit:
		s.scanFuncLit(scope, expr, entry, bare, nil, visited)
	case *ast.Ident:
		s.followFuncIdent(scope, expr.Name, entry, bare, nil, visited)
	}
}

func (s *guardScanner) scanFuncLit(outer *guardScope, lit *ast.FuncLit, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	key := guardVisitKey{fileName: outer.file.name, pos: lit.Pos(), bare: bare}
	if visited[key] {
		return
	}
	visited[key] = true
	scope := outer.clone()
	scope.applyFieldList(lit.Type.Params)
	scope.applyFieldList(lit.Type.Results)
	s.collectBodyBindings(scope, lit.Body)
	s.scanStatements(scope, lit.Body.List, entry, bare, chain, visited)
}

func (s *guardScanner) scanTopFunc(info guardFuncInfo, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	key := guardVisitKey{fileName: info.file.name, pos: info.decl.Pos(), bare: bare}
	if visited[key] {
		return
	}
	visited[key] = true
	scope := &guardScope{
		file:          info.file,
		testingVars:   make(map[string]bool),
		mainFailMask:  make(map[string]bool),
		localFuncLits: make(map[string][]*ast.FuncLit),
		localFuncRefs: make(map[string][]string),
	}
	scope.applyFieldList(info.decl.Recv)
	scope.applyFieldList(info.decl.Type.Params)
	scope.applyFieldList(info.decl.Type.Results)
	s.collectBodyBindings(scope, info.decl.Body)
	s.scanStatements(scope, info.decl.Body.List, entry, bare, chain, visited)
}

func (s *guardScanner) followFuncIdent(scope *guardScope, name, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	if slices.Contains(chain, name) {
		return
	}
	nextChain := append(slices.Clone(chain), name)
	for _, lit := range scope.localFuncLits[name] {
		s.scanFuncLit(scope, lit, entry, bare, nextChain, visited)
	}
	for _, ref := range scope.localFuncRefs[name] {
		if ref != name {
			s.followFuncIdent(scope, ref, entry, bare, nextChain, visited)
		}
	}
	for _, info := range s.topFuncs[name] {
		s.scanTopFunc(info, entry, bare, nextChain, visited)
	}
	for _, v := range s.topFuncVars[name] {
		vScope := &guardScope{
			file:          v.file,
			testingVars:   make(map[string]bool),
			mainFailMask:  make(map[string]bool),
			localFuncLits: make(map[string][]*ast.FuncLit),
			localFuncRefs: make(map[string][]string),
		}
		s.scanFuncLit(vScope, v.lit, entry, bare, nextChain, visited)
	}
	for _, ref := range s.topFuncRefs[name] {
		if ref != name {
			s.followFuncIdent(scope, ref, entry, bare, nextChain, visited)
		}
	}
}

func (s *guardScanner) scanStatements(scope *guardScope, stmts []ast.Stmt, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	for _, stmt := range stmts {
		ast.Inspect(stmt, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			if lit, ok := n.(*ast.FuncLit); ok {
				s.scanFuncLit(scope, lit, entry, bare, chain, visited)
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			s.checkCallExpr(scope, call, entry, bare, chain, visited)
			return true
		})
	}
}

func (s *guardScanner) checkCallExpr(scope *guardScope, call *ast.CallExpr, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		s.checkSelectorCall(scope, fun, entry, chain)
	case *ast.Ident:
		s.checkIdentCall(scope, fun, entry, bare, chain, visited)
	}
}

func (s *guardScanner) checkSelectorCall(scope *guardScope, fun *ast.SelectorExpr, entry string, chain []string) {
	recv, ok := fun.X.(*ast.Ident)
	if !ok {
		return
	}
	if scope.testingVars[recv.Name] && isForbiddenTestingMethod(fun.Sel.Name) {
		s.recordViolation(scope.file.name, fun.Pos(), entry, recv.Name+"."+fun.Sel.Name, chain)
		return
	}
	if scope.file.runtimeAliases[recv.Name] && fun.Sel.Name == "Goexit" {
		s.recordViolation(scope.file.name, fun.Pos(), entry, "runtime.Goexit", chain)
	}
}

func (s *guardScanner) checkIdentCall(scope *guardScope, fun *ast.Ident, entry string, bare bool, chain []string, visited map[guardVisitKey]bool) {
	if scope.file.runtimeDotImport && fun.Name == "Goexit" {
		s.recordViolation(scope.file.name, fun.Pos(), entry, "runtime.Goexit", chain)
		return
	}
	if bare && (fun.Name == "mainFail" || fun.Name == "mainFatalf") && !scope.mainFailMask[fun.Name] {
		s.recordViolation(scope.file.name, fun.Pos(), entry, fun.Name, chain)
		return
	}
	if !scope.localFuncExists(fun.Name) && len(s.topFuncs[fun.Name]) == 0 && len(s.topFuncVars[fun.Name]) == 0 && len(s.topFuncRefs[fun.Name]) == 0 {
		return
	}
	s.followFuncIdent(scope, fun.Name, entry, bare, chain, visited)
}

func (s *guardScope) localFuncExists(name string) bool {
	return len(s.localFuncLits[name]) > 0 || len(s.localFuncRefs[name]) > 0
}

func (s *guardScanner) recordViolation(file string, pos token.Pos, entry, kind string, chain []string) {
	line := s.fset.Position(pos).Line
	chainStr := strings.Join(chain, " -> ")
	key := fmt.Sprintf("%s:%d|%s|%s|%s", file, line, entry, kind, chainStr)
	if s.seenViolated[key] {
		return
	}
	s.seenViolated[key] = true
	s.violations = append(s.violations, guardViolation{
		file:  file,
		line:  line,
		entry: entry,
		kind:  kind,
		chain: chainStr,
	})
}

func isForbiddenTestingMethod(name string) bool {
	switch name {
	case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow":
		return true
	default:
		return false
	}
}

func (s *guardScope) applyFieldList(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		isTesting := isTestingType(field.Type, s.file)
		for _, name := range field.Names {
			if name.Name == "_" {
				continue
			}
			s.testingVars[name.Name] = isTesting
			if name.Name == "mainFail" || name.Name == "mainFatalf" {
				s.mainFailMask[name.Name] = true
			}
		}
	}
}

func isTestingType(expr ast.Expr, fi *guardFileInfo) bool {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return isNamedTestingType(t.X, fi, "T", "B", "F")
	case *ast.SelectorExpr, *ast.Ident:
		return isNamedTestingType(t, fi, "TB")
	default:
		return false
	}
}

func isNamedTestingType(expr ast.Expr, fi *guardFileInfo, names ...string) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := t.X.(*ast.Ident)
		return ok && fi.testingAliases[id.Name] && slices.Contains(names, t.Sel.Name)
	case *ast.Ident:
		return fi.testingDotImport && slices.Contains(names, t.Name)
	default:
		return false
	}
}

func (s *guardScanner) collectBodyBindings(scope *guardScope, body *ast.BlockStmt) {
	for _, stmt := range body.List {
		s.collectStmtBindings(scope, stmt)
	}
}

func (s *guardScanner) collectStmtBindings(scope *guardScope, stmt ast.Stmt) {
	ast.Inspect(stmt, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		switch node := n.(type) {
		case *ast.DeclStmt:
			s.collectDeclBindings(scope, node.Decl)
		case *ast.AssignStmt:
			s.collectAssignBindings(scope, node)
		}
		return true
	})
}

func (s *guardScanner) collectDeclBindings(scope *guardScope, decl ast.Decl) {
	gd, ok := decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return
	}
	for _, spec := range gd.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		explicitTesting := isTestingType(vs.Type, scope.file)
		for i, name := range vs.Names {
			if name.Name == "_" {
				continue
			}
			if explicitTesting {
				scope.testingVars[name.Name] = true
			}
			if i < len(vs.Values) {
				s.bindExpr(scope, name.Name, vs.Values[i])
			}
		}
	}
}

func (s *guardScanner) collectAssignBindings(scope *guardScope, assign *ast.AssignStmt) {
	if assign.Tok != token.DEFINE && assign.Tok != token.ASSIGN {
		return
	}
	for i, lhs := range assign.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok || id.Name == "_" || i >= len(assign.Rhs) {
			continue
		}
		if assign.Tok == token.DEFINE && (id.Name == "mainFail" || id.Name == "mainFatalf") {
			scope.mainFailMask[id.Name] = true
		}
		s.bindExpr(scope, id.Name, assign.Rhs[i])
	}
}

func (s *guardScanner) bindExpr(scope *guardScope, name string, rhs ast.Expr) {
	switch val := rhs.(type) {
	case *ast.FuncLit:
		scope.localFuncLits[name] = append(scope.localFuncLits[name], val)
	case *ast.Ident:
		if scope.testingVars[val.Name] {
			scope.testingVars[name] = true
		}
		scope.localFuncRefs[name] = append(scope.localFuncRefs[name], val.Name)
	}
}

func TestDarwinMainThreadClosureGuard(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	var inputs []parsedTestFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		inputs = append(inputs, parsedTestFile{name: entry.Name(), src: string(data)})
	}
	if len(inputs) == 0 {
		t.Fatal("no *_test.go files found in internal/platform/darwin")
	}
	violations, err := scanMainThreadClosures(inputs)
	if err != nil {
		t.Fatalf("scan closures: %v", err)
	}
	for _, v := range violations {
		t.Errorf("%s", v)
	}
}

func TestDarwinMainThreadClosureGuardDetectsViolations(t *testing.T) {
	t.Run("direct testing fatal skip and runtime goexit", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "direct_test.go",
			src: `package darwin
import (
	rt "runtime"
	tst "testing"
)
func TestDirect(t *tst.T) {
	onMain(t, func() { t.Fatalf("boom") })
	onAnyMain(t, func() { t.Skip("nope") })
	onMain(t, func() { rt.Goexit() })
	var tb tst.TB = t
	onMain(t, func() { tb.FailNow() })
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.Fatalf", "t.Skip", "runtime.Goexit", "tb.FailNow")
	})

	t.Run("nested allocs and local closure penetration", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "nested_test.go",
			src: `package darwin
import "testing"
func TestNested(t *testing.T) {
	var fn func()
	fn = func() {
		testing.AllocsPerRun(1, func() {
			t.Fatal("alloc boom")
		})
	}
	onMain(t, fn)
	onAnyMain(t, func() {
		inner := func() { t.SkipNow() }
		inner()
	})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.Fatal", "t.SkipNow")
	})

	t.Run("cross-file top-level helper transitive closure", func(t *testing.T) {
		inputs := []parsedTestFile{
			{
				name: "caller_test.go",
				src: `package darwin
import "testing"
func TestCaller(t *testing.T) {
	onMain(t, func() { helperA(t) })
}
`,
			},
			{
				name: "helper_test.go",
				src: `package darwin
import "testing"
func helperA(t *testing.T) { helperB(t) }
func helperB(t *testing.T) { t.Skipf("bad") }
`,
			},
		}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.Skipf")
		if !strings.Contains(got[0].chain, "helperA -> helperB") {
			t.Fatalf("expected transitive chain helperA -> helperB, got %q", got[0])
		}
	})

	t.Run("bare dispatch rejects mainFail and mainFatalf", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "bare_test.go",
			src: `package darwin
import "testing"
func TestBare(t *testing.T) {
	gui.Post(func() { mainFail("escape") })
	whenMenuOpens(0, func() { mainFatalf("escape %d", 1) })
	nonGUIMainQueue <- func() { mainFail("escape queue") }
	onMain(t, func() { mainFail("allowed") })
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "mainFail", "mainFatalf", "mainFail")
		for _, v := range got {
			if v.entry == "onMain" {
				t.Fatalf("unexpected violation on guarded onMain entry: %s", v)
			}
		}
	})

	t.Run("drainPostedBatch synchronous headless post is allowed", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "sync_post_test.go",
			src: `package darwin
import "testing"
func TestSyncHeadless(t *testing.T) {
	a := &app{}
	a.Post(func() { t.Fatal("sync ok") })
	a.drainPostedBatch(func() {})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 violations for drainPostedBatch test, got %v", got)
		}
	})
}

func assertGuardKinds(t *testing.T, got []guardViolation, want ...string) {
	t.Helper()
	gotKinds := make([]string, len(got))
	for i, v := range got {
		gotKinds[i] = v.kind
	}
	if !slices.Equal(gotKinds, want) {
		t.Fatalf("violations = %v (kinds %v), want kinds %v", got, gotKinds, want)
	}
}
