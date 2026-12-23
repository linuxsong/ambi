package main

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var defaultRaceRegex = regexp.MustCompile(DefaultRacePattern)

var syncMethodNames = map[string]bool{
	"Load":             true,
	"Store":            true,
	"Swap":             true,
	"Add":              true,
	"And":              true,
	"Or":               true,
	"CompareAndSwap":   true,
	"CompareAndDelete": true,
	"Done":             true,
	"Wait":             true,
	"Go":               true,
	"Do":               true,
	"Signal":           true,
	"Broadcast":        true,
	"LoadOrStore":      true,
	"LoadAndDelete":    true,
	"Delete":           true,
	"Range":            true,
	"Clear":            true,
	"Get":              true,
	"Put":              true,
}

var lockMethodNames = map[string]bool{
	"Lock":     true,
	"RLock":    true,
	"TryLock":  true,
	"TryRLock": true,
	"Unlock":   true,
	"RUnlock":  true,
}

var syncDotTypes = map[string]bool{
	"Mutex":     true,
	"RWMutex":   true,
	"WaitGroup": true,
	"Once":      true,
	"Cond":      true,
	"Map":       true,
	"Pool":      true,
	"Locker":    true,
}

var atomicDotTypes = map[string]bool{
	"Bool":    true,
	"Int32":   true,
	"Int64":   true,
	"Uint32":  true,
	"Uint64":  true,
	"Uintptr": true,
	"Pointer": true,
	"Value":   true,
}

type pkgSymKey struct {
	dir          string
	pkgName      string
	includeTests bool
}

type pkgSyncInfo struct {
	fieldNames         map[string]bool
	varNames           map[string]bool
	promotedTypes      map[string]bool
	baseExportedFields map[string]bool
	baseExportedVars   map[string]bool
	baseExportedTypes  map[string]bool
}

type fileAliases struct {
	sync    map[string]bool
	atomic  map[string]bool
	time    map[string]bool
	runtime map[string]bool
	base    map[string]bool
}

type parsedPkgFile struct {
	file    *ast.File
	aliases fileAliases
}

type concurrencyWalkState struct {
	isTest         bool
	timeAliases    map[string]bool
	runtimeAliases map[string]bool
	baseAliases    map[string]bool
	info           pkgSyncInfo
	hit            bool
}

type concurrencyVisitor struct {
	state  *concurrencyWalkState
	scopes []map[string]bool
}

// EvalConcurrency mirrors race-if-touched using single-file AST analysis (and
// line-regex fallback for malformed Go or custom patterns).
func EvalConcurrency(
	hasBase bool,
	changed []string,
	paths []string,
	pattern *regexp.Regexp,
	readWorkFile func(string) ([]byte, error),
	readBaseFile func(string) ([]byte, error),
) (bool, string) {
	return evalConcurrencyWithFiles(hasBase, changed, paths, pattern, readWorkFile, readBaseFile, nil, nil)
}

// EvalConcurrencyInRepo mirrors race-if-touched with repository-aware
// same-package sync/atomic symbol collection for both working tree and
// mergeBase revisions.
func EvalConcurrencyInRepo(
	repoDir string,
	mergeBase string,
	hasBase bool,
	changed []string,
	paths []string,
	pattern *regexp.Regexp,
) (bool, string) {
	readWork := func(f string) ([]byte, error) { return readRepoFile(repoDir, f) }
	readBase := func(f string) ([]byte, error) { return readGitShowFile(repoDir, mergeBase, f) }
	listWork := func(dir string) ([]string, error) { return listWorkPackageGoFiles(repoDir, dir) }
	listBase := func(dir string) ([]string, error) { return listBasePackageGoFiles(repoDir, mergeBase, dir) }
	return evalConcurrencyWithFiles(hasBase, changed, paths, pattern, readWork, readBase, listWork, listBase)
}

func evalConcurrencyWithFiles(
	hasBase bool,
	changed []string,
	paths []string,
	pattern *regexp.Regexp,
	readWorkFile func(string) ([]byte, error),
	readBaseFile func(string) ([]byte, error),
	listWorkDir func(string) ([]string, error),
	listBaseDir func(string) ([]string, error),
) (bool, string) {
	if !hasBase {
		return true, "no base revision to compare with"
	}
	workCache := map[pkgSymKey]pkgSyncInfo{}
	baseCache := map[pkgSymKey]pkgSyncInfo{}
	loaderFor := func(cache map[pkgSymKey]pkgSyncInfo, f string, readFile func(string) ([]byte, error), listDir func(string) ([]string, error)) func(string) pkgSyncInfo {
		if listDir == nil {
			return nil
		}
		dir := path.Dir(filepath.ToSlash(f))
		includeTests := strings.HasSuffix(f, "_test.go")
		return func(pkgName string) pkgSyncInfo {
			return collectPackageSyncInfo(dir, pkgName, includeTests, cache, listDir, readFile)
		}
	}
	for _, f := range changed {
		if f == "" {
			continue
		}
		for _, p := range paths {
			if strings.HasPrefix(f, p) {
				return true, fmt.Sprintf("%s matches %s", f, p)
			}
		}
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		if data, err := readWorkFile(f); err == nil && fileUsesConcurrency(f, data, pattern, loaderFor(workCache, f, readWorkFile, listWorkDir)) {
			return true, fmt.Sprintf("%s uses concurrency", f)
		}
		if data, err := readBaseFile(f); err == nil && fileUsesConcurrency(f, data, pattern, loaderFor(baseCache, f, readBaseFile, listBaseDir)) {
			return true, fmt.Sprintf("%s used concurrency", f)
		}
	}
	return false, ""
}

func fileUsesConcurrency(filePath string, src []byte, pattern *regexp.Regexp, loadPkg func(string) pkgSyncInfo) bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		re := pattern
		if re == nil {
			re = defaultRaceRegex
		}
		return matchLines(re, src)
	}
	astHit := fileImportsSyncOrAtomic(file)
	if !astHit {
		var info pkgSyncInfo
		if loadPkg != nil && file.Name != nil {
			info = loadPkg(file.Name.Name)
		}
		astHit = hasConcurrencyAST(filePath, file, info)
	}
	if pattern == nil || pattern.String() == DefaultRacePattern {
		return astHit
	}
	return astHit || matchLines(pattern, src)
}

func fileImportsSyncOrAtomic(file *ast.File) bool {
	for _, imp := range file.Imports {
		if impPath, err := strconv.Unquote(imp.Path.Value); err == nil && (impPath == "sync" || impPath == "sync/atomic") {
			return true
		}
	}
	return false
}

func collectConcurrencyAliases(file *ast.File) (syncAliases, atomicAliases, timeAliases, runtimeAliases map[string]bool) {
	syncAliases = map[string]bool{}
	atomicAliases = map[string]bool{}
	timeAliases = map[string]bool{}
	runtimeAliases = map[string]bool{}
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		alias := path.Base(impPath)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if alias == "_" {
			continue
		}
		switch impPath {
		case "sync":
			syncAliases[alias] = true
		case "sync/atomic":
			atomicAliases[alias] = true
		case "time":
			if alias != "." {
				timeAliases[alias] = true
			}
		case "runtime":
			if alias != "." {
				runtimeAliases[alias] = true
			}
		}
	}
	return syncAliases, atomicAliases, timeAliases, runtimeAliases
}

func collectBasePkgAliases(file *ast.File, dir, basePkg string) map[string]bool {
	if basePkg == "" {
		return nil
	}
	dirBase := path.Base(filepath.ToSlash(dir))
	var aliases map[string]bool
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil && imp.Name.Name == "_" {
			continue
		}
		dirMatch := dirBase != "" && dirBase != "." && strings.HasSuffix(impPath, "/"+dirBase)
		if impPath != basePkg && !strings.HasSuffix(impPath, "/"+basePkg) && !dirMatch {
			continue
		}
		alias := basePkg
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		if aliases == nil {
			aliases = map[string]bool{}
		}
		aliases[alias] = true
	}
	return aliases
}

func collectFileAliases(file *ast.File, dir, basePkg string) fileAliases {
	syncA, atomicA, timeA, runtimeA := collectConcurrencyAliases(file)
	return fileAliases{
		sync:    syncA,
		atomic:  atomicA,
		time:    timeA,
		runtime: runtimeA,
		base:    collectBasePkgAliases(file, dir, basePkg),
	}
}

func hasConcurrencyAST(filePath string, file *ast.File, info pkgSyncInfo) bool {
	if fileImportsSyncOrAtomic(file) {
		return true
	}
	var basePkg string
	if strings.HasSuffix(filePath, "_test.go") && file.Name != nil && strings.HasSuffix(file.Name.Name, "_test") {
		basePkg = strings.TrimSuffix(file.Name.Name, "_test")
	}
	fa := collectFileAliases(file, path.Dir(filepath.ToSlash(filePath)), basePkg)
	state := &concurrencyWalkState{
		isTest:         strings.HasSuffix(filePath, "_test.go"),
		timeAliases:    fa.time,
		runtimeAliases: fa.runtime,
		baseAliases:    fa.base,
		info:           info,
	}
	ast.Walk(concurrencyVisitor{state: state}, file)
	return state.hit
}

func (v concurrencyVisitor) childScope() concurrencyVisitor {
	next := make([]map[string]bool, len(v.scopes)+1)
	copy(next, v.scopes)
	next[len(v.scopes)] = map[string]bool{}
	return concurrencyVisitor{state: v.state, scopes: next}
}

func (v concurrencyVisitor) bindLocal(name string, promoted, preserveTrue bool) {
	if len(v.scopes) == 0 || name == "" || name == "_" {
		return
	}
	top := v.scopes[len(v.scopes)-1]
	if preserveTrue && top[name] {
		return
	}
	top[name] = promoted
}

func (v concurrencyVisitor) lookupLocal(name string) (isPromoted, shadowed bool) {
	for _, scope := range slices.Backward(v.scopes) {
		if val, ok := scope[name]; ok {
			return val, true
		}
	}
	return false, false
}

func (v concurrencyVisitor) isShadowed(name string) bool {
	_, shadowed := v.lookupLocal(name)
	return shadowed
}

func (v concurrencyVisitor) isPromotedTypeExpr(expr ast.Expr) bool {
	return isConcurrencyTypeExpr(expr, nil, nil, v.state.info.promotedTypes, v.state.baseAliases, v.state.info.baseExportedTypes)
}

func (v concurrencyVisitor) isInitExpr(expr ast.Expr) bool {
	return isConcurrencyInitExpr(expr, nil, nil, v.state.info.promotedTypes, v.state.baseAliases, v.state.info.baseExportedTypes)
}

func (v concurrencyVisitor) isUnshadowedBaseIdent(expr ast.Expr) bool {
	ident, ok := stripReceiverExpr(expr).(*ast.Ident)
	return ok && v.state.baseAliases[ident.Name] && !v.isShadowed(ident.Name)
}

func (v concurrencyVisitor) selectorIsPromoted(sel *ast.SelectorExpr) bool {
	if v.state.info.fieldNames[sel.Sel.Name] {
		return true
	}
	if len(v.state.baseAliases) == 0 {
		return false
	}
	if v.state.info.baseExportedFields[sel.Sel.Name] {
		return true
	}
	return v.isUnshadowedBaseIdent(sel.X) && v.state.info.baseExportedVars[sel.Sel.Name]
}

func (v concurrencyVisitor) exprIsPromoted(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	if v.isInitExpr(expr) {
		return true
	}
	switch recv := stripReceiverExpr(expr).(type) {
	case *ast.SelectorExpr:
		return v.selectorIsPromoted(recv)
	case *ast.Ident:
		if isPromoted, shadowed := v.lookupLocal(recv.Name); shadowed {
			return isPromoted
		}
		return v.state.info.varNames[recv.Name] || (v.state.baseAliases["."] && v.state.info.baseExportedVars[recv.Name])
	default:
		return false
	}
}

func (v concurrencyVisitor) isPkgConcurrencyFunc(pkgAlias, name string) bool {
	if v.state.timeAliases[pkgAlias] && name == "AfterFunc" {
		return true
	}
	return v.state.runtimeAliases[pkgAlias] && (name == "LockOSThread" || name == "UnlockOSThread")
}

func (v concurrencyVisitor) Visit(n ast.Node) ast.Visitor {
	if n == nil || v.state.hit {
		return nil
	}
	switch x := n.(type) {
	case *ast.GoStmt, *ast.ChanType, *ast.SendStmt, *ast.SelectStmt:
		v.state.hit = true
		return nil
	case *ast.UnaryExpr:
		if x.Op == token.ARROW {
			v.state.hit = true
			return nil
		}
		return v
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && !v.isShadowed(id.Name) && v.isPkgConcurrencyFunc(id.Name, x.Sel.Name) {
			v.state.hit = true
			return nil
		}
		return v
	case *ast.CallExpr:
		if v.callUsesConcurrency(x) {
			v.state.hit = true
			return nil
		}
		return v
	case *ast.FuncDecl:
		v.walkFunc(x.Type, x.Recv, x.Body)
		return nil
	case *ast.FuncLit:
		v.walkFunc(x.Type, nil, x.Body)
		return nil
	case *ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.SwitchStmt, *ast.CaseClause, *ast.CommClause:
		return v.childScope()
	case *ast.RangeStmt:
		v.walkRange(x)
		return nil
	case *ast.TypeSwitchStmt:
		v.walkTypeSwitch(x)
		return nil
	case *ast.ValueSpec:
		v.walkValueSpec(x)
		return nil
	case *ast.AssignStmt:
		if v.walkAssign(x) {
			return v
		}
		return nil
	default:
		return v
	}
}

func (v concurrencyVisitor) walkFunc(ft *ast.FuncType, recv *ast.FieldList, body *ast.BlockStmt) {
	if recv != nil {
		ast.Walk(v, recv)
	}
	if ft != nil {
		ast.Walk(v, ft)
	}
	if v.state.hit {
		return
	}
	child := v.childScope()
	child.bindFieldList(recv)
	if ft != nil {
		child.bindFieldList(ft.Params)
		child.bindFieldList(ft.Results)
	}
	if body == nil {
		return
	}
	for _, stmt := range body.List {
		if stmt != nil {
			ast.Walk(child, stmt)
		}
	}
}

func (v concurrencyVisitor) bindFieldList(fl *ast.FieldList) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		promoted := v.isPromotedTypeExpr(field.Type)
		for _, name := range field.Names {
			if name != nil {
				v.bindLocal(name.Name, promoted, false)
			}
		}
	}
}

func (v concurrencyVisitor) walkRange(x *ast.RangeStmt) {
	if x.X != nil {
		ast.Walk(v, x.X)
	}
	child := v.childScope()
	if x.Tok == token.DEFINE {
		child.bindRangeIdent(x.Key)
		child.bindRangeIdent(x.Value)
	} else {
		if x.Key != nil {
			ast.Walk(child, x.Key)
		}
		if x.Value != nil {
			ast.Walk(child, x.Value)
		}
	}
	if x.Body != nil {
		ast.Walk(child, x.Body)
	}
}

func (v concurrencyVisitor) bindRangeIdent(expr ast.Expr) {
	if id, ok := expr.(*ast.Ident); ok {
		v.bindLocal(id.Name, false, false)
	}
}

func (v concurrencyVisitor) walkTypeSwitch(x *ast.TypeSwitchStmt) {
	child := v.childScope()
	if x.Init != nil {
		ast.Walk(child, x.Init)
	}
	var switchVar string
	if assign, ok := x.Assign.(*ast.AssignStmt); ok && assign.Tok == token.DEFINE && len(assign.Lhs) == 1 && len(assign.Rhs) == 1 {
		if assign.Rhs[0] != nil {
			ast.Walk(child, assign.Rhs[0])
		}
		if id, ok := assign.Lhs[0].(*ast.Ident); ok && id.Name != "_" {
			switchVar = id.Name
			child.bindLocal(switchVar, false, false)
		}
	} else if x.Assign != nil {
		ast.Walk(child, x.Assign)
	}
	if x.Body == nil {
		return
	}
	for _, stmt := range x.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, expr := range cc.List {
			if expr != nil {
				ast.Walk(child, expr)
			}
		}
		caseChild := child.childScope()
		if switchVar != "" && len(cc.List) == 1 && v.isPromotedTypeExpr(cc.List[0]) {
			caseChild.bindLocal(switchVar, true, false)
		}
		for _, bodyStmt := range cc.Body {
			if bodyStmt != nil {
				ast.Walk(caseChild, bodyStmt)
			}
		}
	}
}

func (v concurrencyVisitor) walkValueSpec(x *ast.ValueSpec) {
	if x.Type != nil {
		ast.Walk(v, x.Type)
	}
	for _, val := range x.Values {
		if val != nil {
			ast.Walk(v, val)
		}
	}
	if len(v.scopes) == 0 {
		return
	}
	typePromoted := x.Type != nil && v.isPromotedTypeExpr(x.Type)
	for i, name := range x.Names {
		if name == nil {
			continue
		}
		promoted := typePromoted
		if !promoted && i < len(x.Values) {
			promoted = v.exprIsPromoted(x.Values[i])
		}
		v.bindLocal(name.Name, promoted, false)
	}
}

func (v concurrencyVisitor) walkAssign(x *ast.AssignStmt) bool {
	if x.Tok != token.DEFINE {
		return true
	}
	for _, rhs := range x.Rhs {
		if rhs != nil {
			ast.Walk(v, rhs)
		}
	}
	if len(v.scopes) == 0 {
		return false
	}
	for i, lhs := range x.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		promoted := i < len(x.Rhs) && v.exprIsPromoted(x.Rhs[i])
		v.bindLocal(id.Name, promoted, true)
	}
	return false
}

func (v concurrencyVisitor) callUsesConcurrency(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := sel.Sel.Name
	if v.state.isTest && ((name == "Parallel" && len(call.Args) == 0) || (name == "RunParallel" && len(call.Args) == 1)) {
		return true
	}
	if lockMethodNames[name] && len(call.Args) == 0 {
		return true
	}
	if strings.HasPrefix(name, "CompareAndSwap") {
		return true
	}
	if !syncMethodNames[name] {
		return false
	}
	switch recv := stripReceiverExpr(sel.X).(type) {
	case *ast.SelectorExpr:
		return v.selectorIsPromoted(recv)
	case *ast.Ident:
		if isPromoted, shadowed := v.lookupLocal(recv.Name); shadowed {
			return isPromoted
		}
		return v.state.info.varNames[recv.Name] || (v.state.baseAliases["."] && v.state.info.baseExportedVars[recv.Name])
	case *ast.CompositeLit, *ast.CallExpr:
		return v.isInitExpr(recv)
	default:
		return false
	}
}

func stripReceiverExpr(expr ast.Expr) ast.Expr {
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.UnaryExpr:
			if e.Op != token.AND {
				return expr
			}
			expr = e.X
		default:
			return expr
		}
	}
	return nil
}

func newPkgSyncInfo() pkgSyncInfo {
	return pkgSyncInfo{
		fieldNames:         map[string]bool{},
		varNames:           map[string]bool{},
		promotedTypes:      map[string]bool{},
		baseExportedFields: map[string]bool{},
		baseExportedVars:   map[string]bool{},
		baseExportedTypes:  map[string]bool{},
	}
}

func projectExported(dst, src map[string]bool) {
	for name := range src {
		if token.IsExported(name) {
			dst[name] = true
		}
	}
}

func collectPackageSyncInfo(
	dir string,
	targetPkg string,
	includeTests bool,
	cache map[pkgSymKey]pkgSyncInfo,
	listDir func(string) ([]string, error),
	readFile func(string) ([]byte, error),
) pkgSyncInfo {
	key := pkgSymKey{dir: dir, pkgName: targetPkg, includeTests: includeTests}
	if cached, ok := cache[key]; ok {
		return cached
	}
	info := newPkgSyncInfo()
	var basePkg string
	if includeTests && strings.HasSuffix(targetPkg, "_test") {
		basePkg = strings.TrimSuffix(targetPkg, "_test")
		baseInfo := collectPackageSyncInfo(dir, basePkg, true, cache, listDir, readFile)
		projectExported(info.baseExportedFields, baseInfo.fieldNames)
		projectExported(info.baseExportedVars, baseInfo.varNames)
		projectExported(info.baseExportedTypes, baseInfo.promotedTypes)
	}
	files, err := listDir(dir)
	if err != nil || len(files) == 0 {
		cache[key] = info
		return info
	}
	parsed := parsePackageFiles(dir, targetPkg, basePkg, includeTests, files, readFile)
	embeds := collectPass1Promotions(parsed, info)
	propagatePromotions(embeds, info.promotedTypes)
	collectPass3Symbols(parsed, info)
	cache[key] = info
	return info
}

func parsePackageFiles(dir, targetPkg, basePkg string, includeTests bool, files []string, readFile func(string) ([]byte, error)) []parsedPkgFile {
	var parsedFiles []parsedPkgFile
	fset := token.NewFileSet()
	for _, f := range files {
		if !includeTests && strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := readFile(f)
		if err != nil {
			continue
		}
		parsed, err := parser.ParseFile(fset, f, data, 0)
		if err != nil || parsed.Name == nil || parsed.Name.Name != targetPkg {
			continue
		}
		parsedFiles = append(parsedFiles, parsedPkgFile{
			file:    parsed,
			aliases: collectFileAliases(parsed, dir, basePkg),
		})
	}
	return parsedFiles
}

func collectPass1Promotions(parsedFiles []parsedPkgFile, info pkgSyncInfo) map[string][]string {
	embeds := map[string][]string{}
	for _, pf := range parsedFiles {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			collectTypeSpecsPromotions(gen, pf.aliases, info, embeds)
		}
	}
	return embeds
}

func collectTypeSpecsPromotions(gen *ast.GenDecl, aliases fileAliases, info pkgSyncInfo, embeds map[string][]string) {
	for _, spec := range gen.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || ts.Name == nil || ts.Name.Name == "_" {
			continue
		}
		name := ts.Name.Name
		if ts.Assign.IsValid() {
			if isDirectSyncOrAtomicType(ts.Type, aliases.sync, aliases.atomic) || isDirectNamedType(ts.Type, nil, aliases.base, info.baseExportedTypes) {
				info.promotedTypes[name] = true
			} else if dep := unqualifiedEmbedName(ts.Type); dep != "" {
				embeds[name] = append(embeds[name], dep)
			}
			continue
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok || st.Fields == nil {
			continue
		}
		collectStructEmbeds(name, st, aliases, info, embeds)
	}
}

func collectStructEmbeds(typeName string, st *ast.StructType, aliases fileAliases, info pkgSyncInfo, embeds map[string][]string) {
	for _, field := range st.Fields.List {
		if len(field.Names) != 0 {
			continue
		}
		if isDirectSyncOrAtomicType(field.Type, aliases.sync, aliases.atomic) || isDirectNamedType(field.Type, nil, aliases.base, info.baseExportedTypes) {
			info.promotedTypes[typeName] = true
		} else if dep := unqualifiedEmbedName(field.Type); dep != "" {
			embeds[typeName] = append(embeds[typeName], dep)
		}
	}
}

func hasAnyPromoted(deps []string, promoted map[string]bool) bool {
	for _, dep := range deps {
		if promoted[dep] {
			return true
		}
	}
	return false
}

func propagatePromotions(embeds map[string][]string, promoted map[string]bool) {
	changed := true
	for changed {
		changed = false
		for name, deps := range embeds {
			if !promoted[name] && hasAnyPromoted(deps, promoted) {
				promoted[name] = true
				changed = true
			}
		}
	}
}

func collectPass3Symbols(parsedFiles []parsedPkgFile, info pkgSyncInfo) {
	for _, pf := range parsedFiles {
		for _, decl := range pf.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			switch gen.Tok {
			case token.TYPE:
				collectStructFieldsInDecl(gen, pf.aliases, info.promotedTypes, info.baseExportedTypes, info.fieldNames)
			case token.VAR:
				collectStructFieldsInDecl(gen, pf.aliases, info.promotedTypes, info.baseExportedTypes, info.fieldNames)
				collectVarSyncSymbols(gen, pf.aliases, info.promotedTypes, info.baseExportedTypes, info.varNames)
			default:
			}
		}
	}
}

func collectStructFieldsInDecl(gen *ast.GenDecl, aliases fileAliases, localPromoted, baseExportedTypes, out map[string]bool) {
	ast.Inspect(gen, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		collectStructSyncFields(st, aliases, localPromoted, baseExportedTypes, out)
		return true
	})
}

func collectStructSyncFields(st *ast.StructType, aliases fileAliases, localPromoted, baseExportedTypes, out map[string]bool) {
	for _, field := range st.Fields.List {
		if !isConcurrencyTypeExpr(field.Type, aliases.sync, aliases.atomic, localPromoted, aliases.base, baseExportedTypes) {
			continue
		}
		if len(field.Names) > 0 {
			addIdentNames(field.Names, out)
			continue
		}
		if base := embeddedTypeBaseName(field.Type); base != "" {
			out[base] = true
		}
	}
}

func addIdentNames(names []*ast.Ident, out map[string]bool) {
	for _, name := range names {
		if name != nil && name.Name != "_" {
			out[name.Name] = true
		}
	}
}

func collectVarSyncSymbols(gen *ast.GenDecl, aliases fileAliases, localPromoted, baseExportedTypes, out map[string]bool) {
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		if vs.Type != nil {
			if isConcurrencyTypeExpr(vs.Type, aliases.sync, aliases.atomic, localPromoted, aliases.base, baseExportedTypes) {
				addIdentNames(vs.Names, out)
			}
			continue
		}
		for i, name := range vs.Names {
			if name == nil || name.Name == "_" || i >= len(vs.Values) {
				continue
			}
			if isConcurrencyInitExpr(vs.Values[i], aliases.sync, aliases.atomic, localPromoted, aliases.base, baseExportedTypes) {
				out[name.Name] = true
			}
		}
	}
}

func isDirectSyncOrAtomicType(expr ast.Expr, syncAliases, atomicAliases map[string]bool) bool {
	if len(syncAliases) == 0 && len(atomicAliases) == 0 {
		return false
	}
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.SelectorExpr:
			ident, ok := e.X.(*ast.Ident)
			return ok && (syncAliases[ident.Name] || atomicAliases[ident.Name])
		case *ast.Ident:
			return (syncAliases["."] && syncDotTypes[e.Name]) || (atomicAliases["."] && atomicDotTypes[e.Name])
		default:
			return false
		}
	}
	return false
}

func isSyncOrAtomicTypeExpr(expr ast.Expr, syncAliases, atomicAliases map[string]bool) bool {
	if len(syncAliases) == 0 && len(atomicAliases) == 0 {
		return false
	}
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.ArrayType:
			expr = e.Elt
		case *ast.MapType:
			expr = e.Value
		default:
			return isDirectSyncOrAtomicType(expr, syncAliases, atomicAliases)
		}
	}
	return false
}

func hasNamedTypeCandidates(localSet, baseAliases, baseSet map[string]bool) bool {
	return len(localSet) > 0 || (len(baseAliases) > 0 && len(baseSet) > 0)
}

func isDirectNamedType(expr ast.Expr, localSet, baseAliases, baseSet map[string]bool) bool {
	if !hasNamedTypeCandidates(localSet, baseAliases, baseSet) {
		return false
	}
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return localSet[e.Name] || (baseAliases["."] && baseSet[e.Name])
		case *ast.SelectorExpr:
			ident, ok := e.X.(*ast.Ident)
			return ok && baseAliases[ident.Name] && baseSet[e.Sel.Name]
		default:
			return false
		}
	}
	return false
}

func isNamedTypeExpr(expr ast.Expr, localSet, baseAliases, baseSet map[string]bool) bool {
	if !hasNamedTypeCandidates(localSet, baseAliases, baseSet) {
		return false
	}
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.ArrayType:
			expr = e.Elt
		case *ast.MapType:
			expr = e.Value
		default:
			return isDirectNamedType(expr, localSet, baseAliases, baseSet)
		}
	}
	return false
}

func structHasPromotedEmbed(st *ast.StructType, syncAliases, atomicAliases, localSet, baseAliases, baseSet map[string]bool) bool {
	if st == nil || st.Fields == nil {
		return false
	}
	for _, field := range st.Fields.List {
		if len(field.Names) != 0 {
			continue
		}
		if isDirectSyncOrAtomicType(field.Type, syncAliases, atomicAliases) || isDirectNamedType(field.Type, localSet, baseAliases, baseSet) {
			return true
		}
	}
	return false
}

func isConcurrencyTypeExpr(expr ast.Expr, syncAliases, atomicAliases, localSet, baseAliases, baseSet map[string]bool) bool {
	if isSyncOrAtomicTypeExpr(expr, syncAliases, atomicAliases) || isNamedTypeExpr(expr, localSet, baseAliases, baseSet) {
		return true
	}
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.ArrayType:
			expr = e.Elt
		case *ast.MapType:
			expr = e.Value
		case *ast.StructType:
			return structHasPromotedEmbed(e, syncAliases, atomicAliases, localSet, baseAliases, baseSet)
		default:
			return false
		}
	}
	return false
}

func isConcurrencyInitExpr(expr ast.Expr, syncAliases, atomicAliases, localSet, baseAliases, baseSet map[string]bool) bool {
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.UnaryExpr:
			if e.Op != token.AND {
				return false
			}
			expr = e.X
		case *ast.CompositeLit:
			return isConcurrencyTypeExpr(e.Type, syncAliases, atomicAliases, localSet, baseAliases, baseSet)
		case *ast.CallExpr:
			return isConcurrencyConstructorCall(e, syncAliases, atomicAliases, localSet, baseAliases, baseSet)
		default:
			return false
		}
	}
	return false
}

func isConcurrencyConstructorCall(call *ast.CallExpr, syncAliases, atomicAliases, localSet, baseAliases, baseSet map[string]bool) bool {
	if ident, ok := call.Fun.(*ast.Ident); ok {
		if (ident.Name == "new" && len(call.Args) == 1) || (ident.Name == "make" && len(call.Args) >= 1) {
			return isConcurrencyTypeExpr(call.Args[0], syncAliases, atomicAliases, localSet, baseAliases, baseSet)
		}
		return ident.Name == "NewCond" && syncAliases["."]
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		ident, ok := sel.X.(*ast.Ident)
		return ok && syncAliases[ident.Name] && sel.Sel.Name == "NewCond"
	}
	return false
}

func unqualifiedEmbedName(expr ast.Expr) string {
	for expr != nil {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
	return ""
}

func embeddedTypeBaseName(expr ast.Expr) string {
	for expr != nil {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.SelectorExpr:
			return e.Sel.Name
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
	return ""
}

func listWorkPackageGoFiles(repoDir, dir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(repoDir, filepath.FromSlash(dir)))
	if err != nil {
		return nil, err
	}
	cleanDir := strings.TrimSuffix(filepath.ToSlash(dir), "/")
	var files []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		if cleanDir == "" || cleanDir == "." {
			files = append(files, entry.Name())
		} else {
			files = append(files, cleanDir+"/"+entry.Name())
		}
	}
	return files, nil
}

func listBasePackageGoFiles(repoDir, mergeBase, dir string) ([]string, error) {
	if mergeBase == "" {
		return nil, nil
	}
	cleanDir := strings.TrimSuffix(filepath.ToSlash(dir), "/")
	target := "."
	if cleanDir != "" && cleanDir != "." {
		target = cleanDir + "/"
	}
	cmd := exec.CommandContext(context.Background(), "git", "ls-tree", "--name-only", "-z", mergeBase, "--", target)
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var files []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		if entry == "" || !strings.HasSuffix(entry, ".go") {
			continue
		}
		if cleanDir == "" || cleanDir == "." {
			if strings.Contains(entry, "/") {
				continue
			}
		} else {
			rest, ok := strings.CutPrefix(entry, cleanDir+"/")
			if !ok || strings.Contains(rest, "/") {
				continue
			}
		}
		files = append(files, entry)
	}
	return files, nil
}

// matchLines evaluates re against each line separately, matching POSIX grep -E
// semantics for ^, $ and negated character classes.
func matchLines(re *regexp.Regexp, data []byte) bool {
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if re.Match(line) {
			return true
		}
	}
	return false
}

// GUIHit records why real-window checks are required for a target ("all" or an
// OS name).
type GUIHit struct {
	Target string
	Reason string
}

// GUIPlan is the decision made by gui-if-touched.
type GUIPlan struct {
	Hits       []GUIHit
	RunLocal   bool
	ManualOSes []string
}

var guiTargetOSes = []string{"darwin", "linux", "windows"}

// EvalGUI mirrors D2082's gui-if-touched rule. Patterns are extended regular
// expressions anchored at the start of the relative file path, matching
// `grep -E "^$p"` in the original bash runner.
func EvalGUI(
	hasBase bool,
	changed []string,
	thisOS string,
	commonPatterns []string,
	osPatterns map[string][]string,
) (GUIPlan, error) {
	var plan GUIPlan

	hit, ok, err := matchFirstPath(hasBase, changed, commonPatterns)
	if err != nil {
		return plan, err
	}
	if ok {
		plan.Hits = append(plan.Hits, GUIHit{Target: "all", Reason: hit})
		plan.RunLocal = true
		for _, osName := range guiTargetOSes {
			if osName != thisOS {
				plan.ManualOSes = append(plan.ManualOSes, osName)
			}
		}
		return plan, nil
	}

	for _, osName := range guiTargetOSes {
		f, matched, err := matchFirstPath(hasBase, changed, osPatterns[osName])
		if err != nil {
			return plan, err
		}
		if !matched {
			continue
		}
		plan.Hits = append(plan.Hits, GUIHit{Target: osName, Reason: f})
		if osName == thisOS {
			plan.RunLocal = true
		} else {
			plan.ManualOSes = append(plan.ManualOSes, osName)
		}
	}
	return plan, nil
}

// EvalLayoutCheck reports whether any changed file matches patterns
// (or when there is no merge base), mirroring layoutcheck-if-touched (ADR-097).
func EvalLayoutCheck(hasBase bool, changed []string, patterns []string) (bool, string, error) {
	reason, matched, err := matchFirstPath(hasBase, changed, patterns)
	if err != nil {
		return false, "", fmt.Errorf("invalid layoutcheck path pattern: %w", err)
	}
	return matched, reason, nil
}

func matchFirstPath(hasBase bool, changed []string, patterns []string) (string, bool, error) {
	if !hasBase {
		return "no base revision to compare with", true, nil
	}
	for _, p := range patterns {
		re, err := regexp.Compile("^" + p)
		if err != nil {
			return "", false, fmt.Errorf("invalid GUI path pattern %q: %w", p, err)
		}
		for _, f := range changed {
			if re.MatchString(f) {
				return f, true, nil
			}
		}
	}
	return "", false, nil
}

// EvalDepsOf reports whether any changed file affects the transitive test
// dependency closure of pkgDir (mirroring scripts/bench-ab.sh's go list check).
func EvalDepsOf(repoDir, pkgDir string, hasBase bool, changed []string) (string, bool, error) {
	if !hasBase {
		return "no base revision to compare with", true, nil
	}
	const tmpl = `{{if and .Module .Module.Main}}D {{.Dir}}{{$d := .Dir}}{{range .EmbedFiles}}{{"\n"}}E {{$d}}/{{.}}{{end}}{{range .TestEmbedFiles}}{{"\n"}}E {{$d}}/{{.}}{{end}}{{end}}`
	target := "./" + strings.TrimPrefix(strings.TrimSuffix(pkgDir, "/"), "./")
	cmd := exec.Command("go", "list", "-deps", "-test", "-f", tmpl, target)
	cmd.Dir = repoDir
	out, err := cmd.Output()
	if err != nil {
		return "", false, fmt.Errorf("go list -deps -test %s: %w", target, err)
	}

	// go list reports directories under the path the go command was started
	// in (PWD), which may go through a symlink, as AMBI_TEST_REV's
	// temporary worktree does on macOS (/var -> /private/var); accept both
	// spellings of the root.
	absRoot, err := filepath.Abs(repoDir)
	if err != nil {
		return "", false, err
	}
	roots := []string{filepath.ToSlash(absRoot)}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil && resolved != absRoot {
		roots = append(roots, filepath.ToSlash(resolved))
	}
	relToRoot := func(p string) (string, bool) {
		for _, root := range roots {
			if p == root {
				return ".", true
			}
			if rel, ok := strings.CutPrefix(p, strings.TrimSuffix(root, "/")+"/"); ok {
				return rel, true
			}
		}
		return "", false
	}
	own := strings.TrimSuffix(strings.TrimPrefix(pkgDir, "./"), "/")

	dirs := map[string]bool{}
	files := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		line = strings.TrimSpace(line)
		if len(line) < 3 {
			continue
		}
		kind := line[0]
		p, ok := relToRoot(filepath.ToSlash(strings.TrimSpace(line[2:])))
		if !ok {
			continue
		}
		switch kind {
		case 'D':
			dirs[p] = true
		case 'E':
			files[p] = true
		}
	}
	if !dirs[own] {
		return "", false, fmt.Errorf("go list -deps -test %s: the package is not in its own dependency closure under %s", target, absRoot)
	}

	for _, f := range changed {
		d := filepath.ToSlash(filepath.Dir(f))
		if d == "." && !strings.Contains(f, "/") {
			d = "."
		}
		if strings.HasSuffix(f, "_test.go") && d != own {
			continue
		}
		if f == "go.mod" || f == "go.sum" || f == "go.work" || dirs[d] || files[f] {
			return f, true, nil
		}
		if idx := strings.Index(f, "/testdata/"); idx >= 0 {
			if dirs[f[:idx]] {
				return f, true, nil
			}
		}
	}
	return "", false, nil
}

// ChangedFiles lists tracked modifications since mergeBase and untracked
// non-ignored files, sorted and deduplicated.
func ChangedFiles(repoDir, mergeBase string) ([]string, error) {
	diffCmd := exec.Command("git", "diff", "--no-renames", "--name-only", "-z", mergeBase)
	diffCmd.Dir = repoDir
	diffOut, err := diffCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only %s: %w", mergeBase, err)
	}

	lsCmd := exec.Command("git", "ls-files", "-z", "--others", "--exclude-standard")
	lsCmd.Dir = repoDir
	lsOut, err := lsCmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files --others: %w", err)
	}

	seen := map[string]bool{}
	var files []string
	for _, out := range [][]byte{diffOut, lsOut} {
		for f := range strings.SplitSeq(string(out), "\x00") {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return files, nil
}

func readRepoFile(repoDir, rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(rel)))
}

func readGitShowFile(repoDir, rev, rel string) ([]byte, error) {
	cmd := exec.Command("git", "show", rev+":"+rel)
	cmd.Dir = repoDir
	return cmd.Output()
}
