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

type entryMode uint8

const (
	modeNone entryMode = iota
	modeGuarded
	modeBare
	modeSyncPost
)

func (m entryMode) forbidsTestingFatal() bool {
	return m == modeGuarded || m == modeBare
}

func (m entryMode) forbidsMainFail() bool {
	return m == modeBare || m == modeSyncPost
}

type guardFileInfo struct {
	name             string
	file             *ast.File
	testingAliases   map[string]bool
	testingDotImport bool
	runtimeAliases   map[string]bool
	runtimeDotImport bool
	timeAliases      map[string]bool
}

type guardFuncInfo struct {
	file *guardFileInfo
	decl *ast.FuncDecl
}

type guardFuncVarInfo struct {
	file *guardFileInfo
	lit  *ast.FuncLit
}

type guardIdentRef struct {
	file *guardFileInfo
	name string
}

type guardSelRef struct {
	file *guardFileInfo
	sel  *ast.SelectorExpr
}

type guardVisitKey struct {
	fileName string
	pos      token.Pos
	mode     entryMode
}

type guardScope struct {
	file              *guardFileInfo
	testingVars       map[string]bool
	varTypes          map[string]string
	mainFailMask      map[string]bool
	localFuncLits     map[string][]*ast.FuncLit
	localFuncRefs     map[string][]string
	localSelRefs      map[string][]*ast.SelectorExpr
	syncPostReceivers map[string]bool
}

func newGuardScope(fi *guardFileInfo) *guardScope {
	return &guardScope{
		file:              fi,
		testingVars:       make(map[string]bool),
		varTypes:          make(map[string]string),
		mainFailMask:      make(map[string]bool),
		localFuncLits:     make(map[string][]*ast.FuncLit),
		localFuncRefs:     make(map[string][]string),
		localSelRefs:      make(map[string][]*ast.SelectorExpr),
		syncPostReceivers: make(map[string]bool),
	}
}

func (s *guardScope) clone() *guardScope {
	return &guardScope{
		file:              s.file,
		testingVars:       maps.Clone(s.testingVars),
		varTypes:          maps.Clone(s.varTypes),
		mainFailMask:      maps.Clone(s.mainFailMask),
		localFuncLits:     cloneSliceMap(s.localFuncLits),
		localFuncRefs:     cloneSliceMap(s.localFuncRefs),
		localSelRefs:      cloneSliceMap(s.localSelRefs),
		syncPostReceivers: make(map[string]bool),
	}
}

func (s *guardScope) localFuncExists(name string) bool {
	return len(s.localFuncLits[name]) > 0 || len(s.localFuncRefs[name]) > 0 || len(s.localSelRefs[name]) > 0
}

func cloneSliceMap[T any](in map[string][]T) map[string][]T {
	out := make(map[string][]T, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

type guardScanner struct {
	fset            *token.FileSet
	files           []*guardFileInfo
	topFuncs        map[string][]guardFuncInfo
	methodsByType   map[string]map[string][]guardFuncInfo
	topFuncVars     map[string][]guardFuncVarInfo
	topFuncRefs     map[string][]guardIdentRef
	topSelRefs      map[string][]guardSelRef
	testingFields   map[string]map[string]bool
	fieldTypes      map[string]map[string]string
	funcReturnTypes map[string]string
	methodRetTypes  map[string]map[string]string
	violations      []guardViolation
	seenViolated    map[string]bool
}

func scanMainThreadClosures(inputs []parsedTestFile) ([]guardViolation, error) {
	s := &guardScanner{
		fset:            token.NewFileSet(),
		topFuncs:        make(map[string][]guardFuncInfo),
		methodsByType:   make(map[string]map[string][]guardFuncInfo),
		topFuncVars:     make(map[string][]guardFuncVarInfo),
		topFuncRefs:     make(map[string][]guardIdentRef),
		topSelRefs:      make(map[string][]guardSelRef),
		testingFields:   make(map[string]map[string]bool),
		fieldTypes:      make(map[string]map[string]string),
		funcReturnTypes: make(map[string]string),
		methodRetTypes:  make(map[string]map[string]string),
		seenViolated:    make(map[string]bool),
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
		timeAliases:    make(map[string]bool),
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
		case "time":
			var ignored bool
			recordImportAlias(imp.Name, "time", info.timeAliases, &ignored)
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
			s.indexFuncDecl(fi, d)
		case *ast.GenDecl:
			s.indexGenDecl(fi, d)
		}
	}
}

func (s *guardScanner) indexFuncDecl(fi *guardFileInfo, d *ast.FuncDecl) {
	if d.Body == nil {
		return
	}
	retType := firstReturnTypeName(d.Type.Results)
	if d.Recv == nil {
		s.topFuncs[d.Name.Name] = append(s.topFuncs[d.Name.Name], guardFuncInfo{file: fi, decl: d})
		if retType != "" && s.funcReturnTypes[d.Name.Name] == "" {
			s.funcReturnTypes[d.Name.Name] = retType
		}
		return
	}
	if len(d.Recv.List) == 0 {
		return
	}
	recvType := exprTypeName(d.Recv.List[0].Type)
	if recvType == "" {
		return
	}
	if s.methodsByType[recvType] == nil {
		s.methodsByType[recvType] = make(map[string][]guardFuncInfo)
	}
	s.methodsByType[recvType][d.Name.Name] = append(s.methodsByType[recvType][d.Name.Name], guardFuncInfo{file: fi, decl: d})
	if retType != "" {
		if s.methodRetTypes[recvType] == nil {
			s.methodRetTypes[recvType] = make(map[string]string)
		}
		if s.methodRetTypes[recvType][d.Name.Name] == "" {
			s.methodRetTypes[recvType][d.Name.Name] = retType
		}
	}
}

func (s *guardScanner) indexGenDecl(fi *guardFileInfo, d *ast.GenDecl) {
	switch d.Tok {
	case token.TYPE:
		for _, spec := range d.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				continue
			}
			s.indexStructFields(fi, ts.Name.Name, st)
		}
	case token.VAR:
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
					s.topFuncRefs[ident.Name] = append(s.topFuncRefs[ident.Name], guardIdentRef{file: fi, name: val.Name})
				case *ast.SelectorExpr:
					s.topSelRefs[ident.Name] = append(s.topSelRefs[ident.Name], guardSelRef{file: fi, sel: val})
				}
			}
		}
	}
}

func (s *guardScanner) indexStructFields(fi *guardFileInfo, structName string, st *ast.StructType) {
	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			continue
		}
		isTesting := isTestingType(field.Type, fi)
		ftName := exprTypeName(field.Type)
		for _, name := range field.Names {
			if name.Name == "_" {
				continue
			}
			if isTesting {
				if s.testingFields[structName] == nil {
					s.testingFields[structName] = make(map[string]bool)
				}
				s.testingFields[structName][name.Name] = true
			}
			if ftName != "" {
				if s.fieldTypes[structName] == nil {
					s.fieldTypes[structName] = make(map[string]string)
				}
				s.fieldTypes[structName][name.Name] = ftName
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
		scope := newGuardScope(fi)
		scope.applyFieldList(fn.Recv)
		scope.applyFieldList(fn.Type.Params)
		scope.applyFieldList(fn.Type.Results)
		s.collectBodyBindings(scope, fn.Body)
		s.collectSyncPostReceivers(scope, fn.Body)
		s.scanEntriesInNode(scope, fn.Body, false)
	}
}

func (s *guardScanner) collectSyncPostReceivers(scope *guardScope, body *ast.BlockStmt) {
	for _, stmt := range body.List {
		ast.Inspect(stmt, func(n ast.Node) bool {
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "drainPostedBatch" {
				return true
			}
			if recv, ok := sel.X.(*ast.Ident); ok && recv.Name != "gui" {
				scope.syncPostReceivers[recv.Name] = true
			}
			return true
		})
	}
}

func (s *guardScanner) scanEntriesInNode(scope *guardScope, root ast.Node, inMain bool) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			if node == root {
				return true
			}
			child := scope.clone()
			child.applyFieldList(node.Type.Params)
			child.applyFieldList(node.Type.Results)
			s.collectBodyBindings(child, node.Body)
			s.collectSyncPostReceivers(child, node.Body)
			s.scanEntriesInNode(child, node.Body, inMain)
			return false
		case *ast.CallExpr:
			if entry, mode, arg, ok := classifyDispatchCall(node, scope, inMain); ok {
				s.scanEntryArg(scope, arg, entry, mode)
				if mode == modeGuarded || mode == modeBare {
					s.scanEntryArgNestedEntries(scope, arg, true)
					return false
				}
				return true
			}
		case *ast.SendStmt:
			if id, ok := node.Chan.(*ast.Ident); ok && id.Name == "nonGUIMainQueue" {
				s.scanEntryArg(scope, node.Value, "nonGUIMainQueue", modeBare)
				s.scanEntryArgNestedEntries(scope, node.Value, true)
				return false
			}
		}
		return true
	})
}

func (s *guardScanner) scanEntryArgNestedEntries(scope *guardScope, arg ast.Expr, inMain bool) {
	lit, ok := arg.(*ast.FuncLit)
	if !ok {
		return
	}
	child := scope.clone()
	child.applyFieldList(lit.Type.Params)
	child.applyFieldList(lit.Type.Results)
	s.collectBodyBindings(child, lit.Body)
	s.collectSyncPostReceivers(child, lit.Body)
	s.scanEntriesInNode(child, lit.Body, inMain)
}

func classifyDispatchCall(call *ast.CallExpr, scope *guardScope, inMain bool) (entry string, mode entryMode, arg ast.Expr, ok bool) {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		switch fun.Name {
		case "onMain", "onAnyMain":
			if len(call.Args) == 2 {
				return fun.Name, modeGuarded, call.Args[1], true
			}
		case "whenMenuOpens":
			if len(call.Args) == 2 {
				return "whenMenuOpens", modeBare, call.Args[1], true
			}
		case "dispatchMain":
			if len(call.Args) == 7 && !isIsolatedDeadPumpArg(call.Args[1]) {
				return "dispatchMain", modeGuarded, call.Args[6], true
			}
		}
	case *ast.SelectorExpr:
		if fun.Sel.Name == "Post" && len(call.Args) == 1 {
			if !inMain && isSyncPostReceiver(fun.X, scope) {
				return "Post", modeSyncPost, call.Args[0], true
			}
			return "Post", modeBare, call.Args[0], true
		}
	}
	return "", modeNone, nil, false
}

func isIsolatedDeadPumpArg(arg ast.Expr) bool {
	unary, ok := arg.(*ast.UnaryExpr)
	if !ok || unary.Op != token.AND {
		return false
	}
	id, ok := unary.X.(*ast.Ident)
	return ok && id.Name != "mainPumpDead"
}

func isSyncPostReceiver(expr ast.Expr, scope *guardScope) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name != "gui" && scope.syncPostReceivers[id.Name]
}

func (s *guardScanner) scanEntryArg(scope *guardScope, arg ast.Expr, entry string, mode entryMode) {
	visited := make(map[guardVisitKey]bool)
	s.checkTargetExpr(scope, arg, entry, mode, nil, visited)
}

func (s *guardScanner) checkTargetExpr(scope *guardScope, expr ast.Expr, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	switch target := expr.(type) {
	case *ast.FuncLit:
		s.scanFuncLit(scope, target, entry, mode, chain, visited)
	case *ast.Ident:
		s.followFuncIdent(scope, target.Name, target.Pos(), entry, mode, chain, visited)
	case *ast.SelectorExpr:
		s.checkSelectorTarget(scope, target, entry, mode, chain, visited)
	}
}

func (s *guardScanner) scanFuncLit(outer *guardScope, lit *ast.FuncLit, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	key := guardVisitKey{fileName: outer.file.name, pos: lit.Pos(), mode: mode}
	if visited[key] {
		return
	}
	visited[key] = true
	scope := outer.clone()
	scope.applyFieldList(lit.Type.Params)
	scope.applyFieldList(lit.Type.Results)
	s.collectBodyBindings(scope, lit.Body)
	s.collectSyncPostReceivers(scope, lit.Body)
	s.scanStatements(scope, lit.Body.List, entry, mode, chain, visited)
}

func (s *guardScanner) scanTopFunc(info guardFuncInfo, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	key := guardVisitKey{fileName: info.file.name, pos: info.decl.Pos(), mode: mode}
	if visited[key] {
		return
	}
	visited[key] = true
	scope := newGuardScope(info.file)
	scope.applyFieldList(info.decl.Recv)
	scope.applyFieldList(info.decl.Type.Params)
	scope.applyFieldList(info.decl.Type.Results)
	s.collectBodyBindings(scope, info.decl.Body)
	s.collectSyncPostReceivers(scope, info.decl.Body)
	s.scanStatements(scope, info.decl.Body.List, entry, mode, chain, visited)
}

func (s *guardScanner) followFuncIdent(scope *guardScope, name string, pos token.Pos, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	if slices.Contains(chain, name) {
		return
	}
	if mode.forbidsMainFail() && (name == "mainFail" || name == "mainFatalf") && !scope.mainFailMask[name] {
		s.recordViolation(scope.file.name, pos, entry, name, chain)
		return
	}
	if mode.forbidsTestingFatal() && scope.file.runtimeDotImport && name == "Goexit" {
		s.recordViolation(scope.file.name, pos, entry, "runtime.Goexit", chain)
		return
	}

	nextChain := append(slices.Clone(chain), name)
	if scope.localFuncExists(name) {
		for _, lit := range scope.localFuncLits[name] {
			s.scanFuncLit(scope, lit, entry, mode, nextChain, visited)
		}
		for _, ref := range scope.localFuncRefs[name] {
			if ref != name {
				s.followFuncIdent(scope, ref, pos, entry, mode, nextChain, visited)
			}
		}
		for _, sel := range scope.localSelRefs[name] {
			s.checkSelectorTarget(scope, sel, entry, mode, nextChain, visited)
		}
		return
	}
	s.followTopLevelIdent(name, pos, entry, mode, nextChain, visited)
}

func (s *guardScanner) followTopLevelIdent(name string, pos token.Pos, entry string, mode entryMode, nextChain []string, visited map[guardVisitKey]bool) {
	for _, info := range s.topFuncs[name] {
		s.scanTopFunc(info, entry, mode, nextChain, visited)
	}
	for _, v := range s.topFuncVars[name] {
		s.scanFuncLit(newGuardScope(v.file), v.lit, entry, mode, nextChain, visited)
	}
	for _, ref := range s.topFuncRefs[name] {
		if ref.name != name {
			s.followFuncIdent(newGuardScope(ref.file), ref.name, pos, entry, mode, nextChain, visited)
		}
	}
	for _, sel := range s.topSelRefs[name] {
		s.checkSelectorTarget(newGuardScope(sel.file), sel.sel, entry, mode, nextChain, visited)
	}
}

func (s *guardScanner) scanStatements(scope *guardScope, stmts []ast.Stmt, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	for _, stmt := range stmts {
		ast.Inspect(stmt, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			switch node := n.(type) {
			case *ast.FuncLit:
				s.scanFuncLit(scope, node, entry, mode, chain, visited)
				return false
			case *ast.GoStmt:
				s.checkCallExpr(scope, node.Call, entry, mode, chain, visited, false)
				return false
			case *ast.CallExpr:
				traceArgs := !isDeferredCallbackCall(node, scope.file)
				s.checkCallExpr(scope, node, entry, mode, chain, visited, traceArgs)
				return false
			}
			return true
		})
	}
}

func (s *guardScanner) checkCallExpr(scope *guardScope, call *ast.CallExpr, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool, traceArgs bool) {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		s.checkSelectorTarget(scope, fun, entry, mode, chain, visited)
	case *ast.Ident:
		s.followFuncIdent(scope, fun.Name, fun.Pos(), entry, mode, chain, visited)
	}
	if !traceArgs {
		return
	}
	if _, _, _, isDispatch := classifyDispatchCall(call, scope, mode == modeGuarded || mode == modeBare); isDispatch {
		return
	}
	for _, arg := range call.Args {
		switch expr := arg.(type) {
		case *ast.FuncLit:
			s.scanFuncLit(scope, expr, entry, mode, chain, visited)
		case *ast.Ident:
			s.checkArgFuncIdent(scope, expr, entry, mode, chain, visited)
		case *ast.SelectorExpr:
			s.checkSelectorTarget(scope, expr, entry, mode, chain, visited)
		default:
			s.scanExprNestedCalls(scope, expr, entry, mode, chain, visited)
		}
	}
}

func (s *guardScanner) checkArgFuncIdent(scope *guardScope, id *ast.Ident, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	if mode.forbidsMainFail() && (id.Name == "mainFail" || id.Name == "mainFatalf") && !scope.mainFailMask[id.Name] {
		s.recordViolation(scope.file.name, id.Pos(), entry, id.Name, chain)
		return
	}
	if mode.forbidsTestingFatal() && scope.file.runtimeDotImport && id.Name == "Goexit" {
		s.recordViolation(scope.file.name, id.Pos(), entry, "runtime.Goexit", chain)
		return
	}
	if scope.localFuncExists(id.Name) || len(s.topFuncs[id.Name]) > 0 || len(s.topFuncVars[id.Name]) > 0 || len(s.topFuncRefs[id.Name]) > 0 || len(s.topSelRefs[id.Name]) > 0 {
		s.followFuncIdent(scope, id.Name, id.Pos(), entry, mode, chain, visited)
	}
}

func (s *guardScanner) scanExprNestedCalls(scope *guardScope, expr ast.Expr, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	ast.Inspect(expr, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			s.scanFuncLit(scope, node, entry, mode, chain, visited)
			return false
		case *ast.CallExpr:
			traceArgs := !isDeferredCallbackCall(node, scope.file)
			s.checkCallExpr(scope, node, entry, mode, chain, visited, traceArgs)
			return false
		}
		return true
	})
}

func isDeferredCallbackCall(call *ast.CallExpr, fi *guardFileInfo) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if sel.Sel.Name == "Cleanup" {
		return true
	}
	if id, ok := sel.X.(*ast.Ident); ok && fi.timeAliases[id.Name] && sel.Sel.Name == "AfterFunc" {
		return true
	}
	return false
}

func (s *guardScanner) checkSelectorTarget(scope *guardScope, fun *ast.SelectorExpr, entry string, mode entryMode, chain []string, visited map[guardVisitKey]bool) {
	if mode.forbidsTestingFatal() {
		if s.isTestingExpr(scope, fun.X) && isForbiddenTestingMethod(fun.Sel.Name) {
			s.recordViolation(scope.file.name, fun.Pos(), entry, formatSelectorTarget(fun), chain)
			return
		}
		if isRuntimeExpr(scope, fun.X) && fun.Sel.Name == "Goexit" {
			s.recordViolation(scope.file.name, fun.Pos(), entry, "runtime.Goexit", chain)
			return
		}
	}
	recvType := s.resolveExprType(scope, fun.X)
	if recvType == "" {
		return
	}
	methods := s.methodsByType[recvType][fun.Sel.Name]
	if len(methods) == 0 {
		return
	}
	nextChain := append(slices.Clone(chain), recvType+"."+fun.Sel.Name)
	for _, info := range methods {
		s.scanTopFunc(info, entry, mode, nextChain, visited)
	}
}

func (s *guardScanner) isTestingExpr(scope *guardScope, expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return scope.testingVars[e.Name]
	case *ast.SelectorExpr:
		baseType := s.resolveExprType(scope, e.X)
		return baseType != "" && s.testingFields[baseType][e.Sel.Name]
	default:
		return false
	}
}

func isRuntimeExpr(scope *guardScope, expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && scope.file.runtimeAliases[id.Name]
}

func (s *guardScanner) resolveExprType(scope *guardScope, expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return scope.varTypes[e.Name]
	case *ast.StarExpr:
		return s.resolveExprType(scope, e.X)
	case *ast.ParenExpr:
		return s.resolveExprType(scope, e.X)
	case *ast.UnaryExpr:
		if e.Op == token.AND {
			return s.resolveExprType(scope, e.X)
		}
		return ""
	case *ast.CompositeLit:
		return exprTypeName(e.Type)
	case *ast.SelectorExpr:
		baseType := s.resolveExprType(scope, e.X)
		if baseType == "" {
			return ""
		}
		return s.fieldTypes[baseType][e.Sel.Name]
	case *ast.CallExpr:
		switch fun := e.Fun.(type) {
		case *ast.Ident:
			if fun.Name == "new" && len(e.Args) == 1 {
				return exprTypeName(e.Args[0])
			}
			return s.funcReturnTypes[fun.Name]
		case *ast.SelectorExpr:
			baseType := s.resolveExprType(scope, fun.X)
			if baseType == "" {
				return ""
			}
			return s.methodRetTypes[baseType][fun.Sel.Name]
		}
	}
	return ""
}

func formatSelectorTarget(sel *ast.SelectorExpr) string {
	return formatExprName(sel.X) + "." + sel.Sel.Name
}

func formatExprName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return formatExprName(e.X) + "." + e.Sel.Name
	default:
		return "expr"
	}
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
		tName := exprTypeName(field.Type)
		for _, name := range field.Names {
			if name.Name == "_" {
				continue
			}
			s.testingVars[name.Name] = isTesting
			if tName != "" {
				s.varTypes[name.Name] = tName
			} else {
				delete(s.varTypes, name.Name)
			}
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

func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.Ident:
		return t.Name
	default:
		return ""
	}
}

func firstReturnTypeName(results *ast.FieldList) string {
	if results == nil || len(results.List) == 0 {
		return ""
	}
	return exprTypeName(results.List[0].Type)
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
		explicitType := exprTypeName(vs.Type)
		for i, name := range vs.Names {
			if name.Name == "_" {
				continue
			}
			if vs.Type != nil {
				scope.testingVars[name.Name] = explicitTesting
				if explicitType != "" {
					scope.varTypes[name.Name] = explicitType
				} else {
					delete(scope.varTypes, name.Name)
				}
			}
			if i < len(vs.Values) {
				s.bindExpr(scope, name.Name, vs.Values[i], true)
			}
			if name.Name == "mainFail" || name.Name == "mainFatalf" {
				scope.mainFailMask[name.Name] = true
			}
		}
	}
}

func (s *guardScanner) collectAssignBindings(scope *guardScope, assign *ast.AssignStmt) {
	if assign.Tok != token.DEFINE && assign.Tok != token.ASSIGN {
		return
	}
	isDefine := assign.Tok == token.DEFINE
	for i, lhs := range assign.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok || id.Name == "_" || i >= len(assign.Rhs) {
			continue
		}
		s.bindExpr(scope, id.Name, assign.Rhs[i], isDefine)
		if isDefine && (id.Name == "mainFail" || id.Name == "mainFatalf") {
			scope.mainFailMask[id.Name] = true
		}
	}
}

func (s *guardScanner) bindExpr(scope *guardScope, name string, rhs ast.Expr, isDefine bool) {
	if typ := s.resolveExprType(scope, rhs); typ != "" {
		scope.varTypes[name] = typ
	} else if isDefine {
		delete(scope.varTypes, name)
	}

	switch val := rhs.(type) {
	case *ast.FuncLit:
		scope.localFuncLits[name] = append(scope.localFuncLits[name], val)
		if isDefine {
			scope.testingVars[name] = false
		}
	case *ast.Ident:
		if scope.testingVars[val.Name] {
			scope.testingVars[name] = true
		} else if isDefine {
			scope.testingVars[name] = false
		}
		scope.localFuncRefs[name] = append(scope.localFuncRefs[name], val.Name)
	case *ast.SelectorExpr:
		if s.isTestingExpr(scope, val) {
			scope.testingVars[name] = true
		} else if isDefine {
			scope.testingVars[name] = false
		}
		scope.localSelRefs[name] = append(scope.localSelRefs[name], val)
	default:
		if isDefine {
			scope.testingVars[name] = false
		}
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

	t.Run("bare dispatch rejects mainFail mainFatalf t.Fatalf and runtime.Goexit", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "bare_test.go",
			src: `package darwin
import (
	"runtime"
	"testing"
)
func TestBare(t *testing.T) {
	gui.Post(func() { mainFail("escape") })
	whenMenuOpens(0, func() { mainFatalf("escape %d", 1) })
	nonGUIMainQueue <- func() { mainFail("escape queue") }
	gui.Post(func() { t.Fatalf("fatal in post") })
	whenMenuOpens(0, func() { runtime.Goexit() })
	nonGUIMainQueue <- func() { t.Skip("skip in queue") }
	onMain(t, func() { mainFail("allowed") })
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "mainFail", "mainFatalf", "mainFail", "t.Fatalf", "runtime.Goexit", "t.Skip")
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

	t.Run("nested scopes derive subtest params and local closures", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "subtest_scope_test.go",
			src: `package darwin
import "testing"
func TestSubScopes(t *testing.T) {
	t.Run("sub", func(sub *testing.T) {
		bad := func() { sub.Fatalf("sub boom") }
		onMain(sub, bad)
	})
	onMain(t, func() {
		failHere := func() { mainFail("bad in menu") }
		whenMenuOpens(0, failHere)
	})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "sub.Fatalf", "mainFail")
	})

	t.Run("drainPostedBatch scoping rejects gui other subtest inMain and mainFail", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "drain_scope_test.go",
			src: `package darwin
import "testing"
func TestDrainScoping(t *testing.T) {
	a := &app{}
	a.Post(func() { t.Fatal("sync ok") })
	a.Post(func() { mainFail("forbidden in sync post") })
	a.drainPostedBatch(func() {})
	t.Run("gui", func(sub *testing.T) {
		gui.Post(func() { sub.Fatal("bad gui") })
	})
	t.Run("other", func(sub *testing.T) {
		a.Post(func() { sub.Fatal("no drain in subtest") })
	})
	onAnyMain(t, func() {
		b := &app{}
		b.Post(func() { t.Fatal("post inside onAnyMain") })
		b.drainPostedBatch(func() {})
	})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "mainFail", "sub.Fatal", "sub.Fatal", "t.Fatal")
	})

	t.Run("selector targets struct testing field and methods", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "selector_test.go",
			src: `package darwin
import (
	"runtime"
	"testing"
)
type fx struct {
	t *testing.T
}
func newFx(t *testing.T) *fx { return &fx{t: t} }
func (f *fx) assertBad() { f.t.Fatalf("field fatal") }
func TestSelectors(t *testing.T) {
	onMain(t, t.FailNow)
	onMain(t, runtime.Goexit)
	die := t.FailNow
	onMain(t, die)
	f := newFx(t)
	onMain(t, func() { f.t.Fatal("direct field") })
	onMain(t, f.assertBad)
	onAnyMain(t, func() { f.assertBad() })
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.FailNow", "runtime.Goexit", "t.FailNow", "f.t.Fatal", "f.t.Fatalf", "f.t.Fatalf")
	})

	t.Run("mainFail alias and dot import Goexit", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "alias_test.go",
			src: `package darwin
import (
	. "runtime"
	"testing"
)
func TestAlias(t *testing.T) {
	fail := mainFail
	gui.Post(func() { fail("aliased") })
	onMain(t, func() { Goexit() })
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "mainFail", "runtime.Goexit")
	})

	t.Run("lexical shadowing sync wrapper args and deferred exclusions", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "shadow_wrapper_test.go",
			src: `package darwin
import (
	"testing"
	"time"
)
func sharedHelper(t *testing.T) { t.Fatal("top level") }
func withPool(fn func()) { fn() }
func TestShadowAndWrapper(t *testing.T) {
	sharedHelper := func() {}
	onMain(t, sharedHelper)
	checkWrap := func() { t.Fatalf("wrapped") }
	checkAlloc := func() { t.Fatal("alloc wrapped") }
	deferredSafe := func() { t.Fatalf("cleanup safe") }
	afterSafe := func() { t.Fatal("afterFunc safe") }
	onMain(t, func() {
		withPool(checkWrap)
		testing.AllocsPerRun(10, checkAlloc)
		t.Cleanup(deferredSafe)
		time.AfterFunc(time.Millisecond, afterSafe)
	})
	onMain(t, func() {
		var t int
		_ = t
	})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.Fatalf", "t.Fatal")
	})

	t.Run("dispatchMain guard distinguishes live pump from isolated dead flag", func(t *testing.T) {
		inputs := []parsedTestFile{{
			name: "dispatch_main_test.go",
			src: `package darwin
import (
	"runtime"
	"sync/atomic"
	"testing"
)
func TestDispatchMainGuard(t *testing.T) {
	dispatchMain(t, &mainPumpDead, nil, 0, false, "live", func() {
		t.Fatalf("bad on live")
	})
	var localDead atomic.Bool
	dispatchMain(t, &localDead, nil, 0, false, "isolated", func() {
		runtime.Goexit()
	})
}
`,
		}}
		got, err := scanMainThreadClosures(inputs)
		if err != nil {
			t.Fatal(err)
		}
		assertGuardKinds(t, got, "t.Fatalf")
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
