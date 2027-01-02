package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	testHarnessFileName  = "test_harness_test.go"
	testFakesFileName    = "test_fakes_test.go"
	corebridgeImportPath = "github.com/linuxsong/ambi/internal/corebridge"
	minLargeFakeMethods  = 6
)

type testIssue struct {
	file     string
	line     int
	symbol   string
	rule     string
	detail   string
	severity string // "FAIL" or "WARN"
}

type testFuncLoc struct {
	name string
	line int
}

type subtestKey struct {
	enclosing string
	name      string
}

type subtestLoc struct {
	enclosing string
	name      string
	line      int
}

type largeFakeLoc struct {
	name    string
	line    int
	methods int
}

type testFileSummary struct {
	pkgName            string
	generated          bool
	testFuncs          []testFuncLoc
	testFuncSet        map[string]bool
	subtests           []subtestLoc
	subtestCounts      map[subtestKey]int
	headlessWrappers   []testFuncLoc
	headlessWrapperSet map[string]bool
	largeFakes         []largeFakeLoc
	largeFakeSet       map[string]bool
}

type parsedTestCandidate struct {
	candidate fileCandidate
	before    *testFileSummary
	after     *testFileSummary
}

type pkgTestKey struct {
	dir     string
	pkgName string
}

type pkgBeforePool struct {
	funcs    map[string]int
	subtests map[string]int
	wrappers map[string]int
	fakes    map[string]int
}

var (
	reTokRound                = regexp.MustCompile(`^r[0-9]+$`)
	reTokRoundWord            = regexp.MustCompile(`^round[0-9]+$`)
	reTokDecision             = regexp.MustCompile(`^d[0-9]{4}$`)
	reTokFourDigits           = regexp.MustCompile(`^[0-9]{4}$`)
	reTokDigitsOnly           = regexp.MustCompile(`^[0-9]+$`)
	reTokADR                  = regexp.MustCompile(`^adr[0-9]+$`)
	reTokStage                = regexp.MustCompile(`^stage[0-9]+[a-z0-9]*$`)
	reTokPhaseNum             = regexp.MustCompile(`^phase[0-9]+$`)
	reTokPhaseDelivery        = regexp.MustCompile(`^phase[0-9]+[a-z][a-z0-9]*$`)
	reTokPhaseSplitSuffix     = regexp.MustCompile(`^(?:[A-F]|[a-fA-F][0-9]+)$`)
	reTokRouteWave            = regexp.MustCompile(`^(?:route|wave)[0-9]+$`)
	reTokNumSuffix            = regexp.MustCompile(`^[0-9]+[a-z0-9]*$`)
	reTokMilestoneM           = regexp.MustCompile(`^m[0-9]+$`)
	reTokMilestone            = regexp.MustCompile(`^m[0-9]+[a-c][0-9]*$`)
	reTokMilestoneSplitSuffix = regexp.MustCompile(`^(?:[A-C]|[a-cA-C][0-9]+)$`)
	reTokPriority             = regexp.MustCompile(`^p[0-2]$`)
	reTokAnyPriority          = regexp.MustCompile(`^p[0-9]+$`)
)

var graphicsR8Context = map[string]bool{
	"mask": true, "masks": true, "tex": true, "texture": true, "textures": true,
	"glyph": true, "glyphs": true, "atlas": true, "alpha": true, "unorm": true,
	"pixel": true, "pixels": true, "image": true, "images": true, "a8": true,
	"rgba": true, "bgra": true, "srgb": true, "yuv": true, "bitmap": true,
	"mipmap": true, "raster": true, "rasterizer": true, "sampler": true,
	"blit": true, "blitter": true, "blend": true, "swizzle": true,
	"subpixel": true, "texel": true, "texels": true,
}

var graphicsRenderContext = map[string]bool{
	"render": true, "renderer": true, "rendering": true, "gpu": true,
	"paint": true, "swrender": true, "shader": true, "shaders": true,
}

var strongBezierContext = map[string]bool{
	"bezier": true, "cubic": true, "quadratic": true,
	"spline": true, "catmull": true, "hermite": true,
}

func isProcessFilenameWord(tok string) bool {
	switch tok {
	case "closure", "converge", "regress", "regression", "regressions":
		return true
	default:
		return false
	}
}

func hasGraphicsR8Context(tokens []string) bool {
	hasSampling := false
	hasRender := false
	for _, raw := range tokens {
		tok := strings.ToLower(raw)
		if graphicsR8Context[tok] {
			return true
		}
		if tok == "sampling" {
			hasSampling = true
		}
		if graphicsRenderContext[tok] {
			hasRender = true
		}
	}
	return hasSampling && hasRender
}

func hasStrongBezierContext(tokens []string) bool {
	for i, raw := range tokens {
		tok := strings.ToLower(raw)
		if strongBezierContext[tok] {
			return true
		}
		if isControlPointPair(tokens, i, tok) {
			return true
		}
	}
	return false
}

func isControlPointPair(tokens []string, idx int, tok string) bool {
	if (tok != "control" && tok != "ctrl") || idx+1 >= len(tokens) {
		return false
	}
	switch strings.ToLower(tokens[idx+1]) {
	case "point", "points", "pt", "pts":
		return true
	default:
		return false
	}
}

func isRadiusContext(tokens []string, idx int) bool {
	if idx+1 >= len(tokens) {
		return false
	}
	next := strings.ToLower(tokens[idx+1])
	return next == "radius" || next == "radii"
}

func isAllowedRoundToken(tokens []string, idx int, tok string) bool {
	if tok == "r8" && hasGraphicsR8Context(tokens) {
		return true
	}
	return isRadiusContext(tokens, idx)
}

func isExplicitReviewTicket(tokens []string, idx int, tok string) bool {
	if idx == 0 || !reTokAnyPriority.MatchString(tok) {
		return false
	}
	prev := strings.ToLower(tokens[idx-1])
	return prev == "u" || prev == "r"
}

func isSplitDecisionID(tokens []string, idx int, tok string) bool {
	return tok == "d" && idx+1 < len(tokens) && reTokFourDigits.MatchString(tokens[idx+1])
}

func isSplitADRID(tokens []string, idx int, tok string) bool {
	return tok == "adr" && idx+1 < len(tokens) && reTokDigitsOnly.MatchString(tokens[idx+1])
}

func isMilestonePair(tokens []string, idx int, tok string) bool {
	if !reTokMilestoneM.MatchString(tok) || idx+1 >= len(tokens) {
		return false
	}
	nextRaw := tokens[idx+1]
	return reTokNumSuffix.MatchString(strings.ToLower(nextRaw)) || reTokMilestoneSplitSuffix.MatchString(nextRaw)
}

func isSplitPhaseDeliveryPair(tokens []string, idx int, tok string) bool {
	return reTokPhaseNum.MatchString(tok) && idx+1 < len(tokens) && reTokPhaseSplitSuffix.MatchString(tokens[idx+1])
}

func isPreMilestonePair(tokens []string, idx int, tok string) bool {
	return tok == "pre" && idx+1 < len(tokens) && reTokNumSuffix.MatchString(strings.ToLower(tokens[idx+1]))
}

func isPatchSmellPair(tokens []string, idx int, tok string) bool {
	if tok == "patchsmell" {
		return true
	}
	return tok == "smell" && idx > 0 && strings.EqualFold(tokens[idx-1], "patch")
}

// matchProcessTestFilename reports whether a *_test.go path uses process-oriented
// naming (review rounds, ticket severities, decision/ADR numbers, delivery stages,
// milestones, or generic closure/regression buckets) instead of a behavior domain.
func matchProcessTestFilename(relPath string) (string, bool) {
	base := path.Base(relPath)
	if !strings.HasSuffix(base, "_test.go") {
		return "", false
	}
	stem := strings.TrimSuffix(base, "_test.go")
	tokens := splitSubtestTokens(stem)
	for i, raw := range tokens {
		tok := strings.ToLower(raw)
		if reason, hit := matchCommonProcessToken(tokens, i, raw, tok); hit {
			return reason, true
		}
		if isProcessFilenameWord(tok) {
			return fmt.Sprintf("process bucket token %q", raw), true
		}
	}
	return "", false
}

// splitIdentTokens splits a Go identifier suffix into CamelCase and underscore
// words while keeping acronyms with trailing digits (e.g. D4720, ADR125, R8, UTF8)
// intact as single tokens.
func splitIdentTokens(s string) []string {
	var tokens []string
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			if start >= 0 {
				tokens = append(tokens, s[start:i])
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
			continue
		}
		if shouldSplitIdentAt(s, i) {
			tokens = append(tokens, s[start:i])
			start = i
		}
	}
	if start >= 0 {
		tokens = append(tokens, s[start:])
	}
	return tokens
}

func splitSubtestTokens(s string) []string {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
	})
	tokens := make([]string, 0, len(words))
	for _, w := range words {
		tokens = append(tokens, splitIdentTokens(w)...)
	}
	return tokens
}

func shouldSplitIdentAt(s string, i int) bool {
	if i <= 0 || !isUpperASCII(s[i]) {
		return false
	}
	prev := s[i-1]
	if isLowerASCII(prev) || isDigitASCII(prev) {
		return true
	}
	return isUpperASCII(prev) && i+1 < len(s) && isLowerASCII(s[i+1])
}

func isUpperASCII(b byte) bool { return b >= 'A' && b <= 'Z' }
func isLowerASCII(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigitASCII(b byte) bool { return b >= '0' && b <= '9' }

// matchProcessTestFuncName reports whether a top-level Test* identifier encodes
// review rounds, ticket severities, decision/ADR numbers, or stage/milestone tags.
func matchProcessTestFuncName(name string) (string, bool) {
	if !strings.HasPrefix(name, "Test") || len(name) == len("Test") {
		return "", false
	}
	return matchIdentifierTokens(splitIdentTokens(name[len("Test"):]))
}

// matchProcessSubtestName reports whether a literal t.Run("...") subtest name
// carries review tickets, round tags, decision/ADR numbers, or stage/milestone tags.
func matchProcessSubtestName(name string) (string, bool) {
	return matchIdentifierTokens(splitSubtestTokens(name))
}

func matchIdentifierTokens(tokens []string) (string, bool) {
	for i, raw := range tokens {
		tok := strings.ToLower(raw)
		if reason, hit := matchCommonProcessToken(tokens, i, raw, tok); hit {
			return reason, true
		}
		if reason, hit := matchProcessBucketToken(tokens, i, tok); hit {
			return reason, true
		}
	}
	return "", false
}

func matchCommonProcessToken(tokens []string, idx int, raw, tok string) (string, bool) {
	switch {
	case isExplicitReviewTicket(tokens, idx, tok):
		return fmt.Sprintf("review ticket tag %q", tokens[idx-1]+"_"+raw), true
	case isPatchSmellPair(tokens, idx, tok):
		return "review tag \"patch_smell\"", true
	case reTokDecision.MatchString(tok):
		return fmt.Sprintf("decision ID %q (put D-number in comments)", raw), true
	case isSplitDecisionID(tokens, idx, tok):
		return fmt.Sprintf("decision ID %q (put D-number in comments)", raw+"_"+tokens[idx+1]), true
	case reTokADR.MatchString(tok):
		return fmt.Sprintf("ADR ID %q (put ADR-number in comments)", raw), true
	case isSplitADRID(tokens, idx, tok):
		return fmt.Sprintf("ADR ID %q (put ADR-number in comments)", raw+"_"+tokens[idx+1]), true
	case reTokRound.MatchString(tok):
		if isAllowedRoundToken(tokens, idx, tok) {
			return "", false
		}
		return fmt.Sprintf("review round tag %q", raw), true
	case reTokRoundWord.MatchString(tok):
		return fmt.Sprintf("review round tag %q", raw), true
	case reTokPriority.MatchString(tok):
		if hasStrongBezierContext(tokens) {
			return "", false
		}
		return fmt.Sprintf("review severity tag %q", raw), true
	case reTokStage.MatchString(tok):
		return fmt.Sprintf("delivery stage tag %q", raw), true
	case reTokPhaseDelivery.MatchString(tok):
		return fmt.Sprintf("delivery phase tag %q", raw), true
	case isSplitPhaseDeliveryPair(tokens, idx, tok):
		return fmt.Sprintf("delivery phase tag %q", raw+tokens[idx+1]), true
	case reTokRouteWave.MatchString(tok):
		return fmt.Sprintf("process route/wave tag %q", raw), true
	case isMilestonePair(tokens, idx, tok):
		return fmt.Sprintf("milestone tag %q", raw+"_"+tokens[idx+1]), true
	case isPreMilestonePair(tokens, idx, tok):
		return fmt.Sprintf("pre-milestone tag %q", raw+"_"+tokens[idx+1]), true
	case reTokMilestone.MatchString(tok):
		return fmt.Sprintf("milestone tag %q", raw), true
	default:
		return "", false
	}
}

func matchProcessBucketToken(tokens []string, idx int, tok string) (string, bool) {
	isLast := idx == len(tokens)-1
	switch {
	case tok == "regressions":
		return fmt.Sprintf("generic bucket %q", tokens[idx]), true
	case (tok == "regression" || tok == "regress") && isLast:
		return fmt.Sprintf("generic bucket suffix %q", tokens[idx]), true
	case tok == "closure" && isProcessClosureToken(tokens, idx):
		return fmt.Sprintf("process tag %q", tokens[idx]), true
	case tok == "converge" && isLast:
		return fmt.Sprintf("process suffix %q", tokens[idx]), true
	default:
		return "", false
	}
}

func isProcessClosureToken(tokens []string, idx int) bool {
	if idx == len(tokens)-1 {
		return true
	}
	if idx == 0 {
		return false
	}
	prev := strings.ToLower(tokens[idx-1])
	return prev == "final" || prev == "deep"
}

func parseTestFileSummary(relPath string, src []byte) (*testFileSummary, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	if ast.IsGenerated(file) {
		return &testFileSummary{generated: true}, nil
	}

	s := &testFileSummary{
		pkgName:            file.Name.Name,
		testFuncSet:        make(map[string]bool),
		subtestCounts:      make(map[subtestKey]int),
		headlessWrapperSet: make(map[string]bool),
		largeFakeSet:       make(map[string]bool),
	}

	cbAliases := corebridgeImportAliases(file)
	structLines := collectStructDeclLines(fset, file)
	methodCounts := make(map[string]int)

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil {
			continue
		}
		if fn.Recv != nil {
			enclosing := fn.Name.Name
			if recvName := receiverBaseIdent(fn.Recv); recvName != "" {
				methodCounts[recvName]++
				enclosing = recvName + "." + fn.Name.Name
			}
			collectSubtestLiterals(fset, enclosing, fn.Recv, fn.Type, fn.Body, s)
			continue
		}
		line := fset.Position(fn.Pos()).Line
		name := fn.Name.Name
		if isGoTestFunc(fn) {
			s.testFuncs = append(s.testFuncs, testFuncLoc{name: name, line: line})
			s.testFuncSet[name] = true
			collectSubtestLiterals(fset, name, nil, fn.Type, fn.Body, s)
			continue
		}
		collectSubtestLiterals(fset, name, nil, fn.Type, fn.Body, s)
		if isHeadlessHelperWrapper(fn, cbAliases) {
			s.headlessWrappers = append(s.headlessWrappers, testFuncLoc{name: name, line: line})
			s.headlessWrapperSet[name] = true
		}
	}

	for name, line := range structLines {
		if count := methodCounts[name]; count >= minLargeFakeMethods {
			s.largeFakes = append(s.largeFakes, largeFakeLoc{name: name, line: line, methods: count})
			s.largeFakeSet[name] = true
		}
	}
	slices.SortFunc(s.largeFakes, func(a, b largeFakeLoc) int {
		if a.line != b.line {
			return a.line - b.line
		}
		return strings.Compare(a.name, b.name)
	})
	return s, nil
}

func corebridgeImportAliases(file *ast.File) map[string]bool {
	aliases := make(map[string]bool)
	for _, imp := range file.Imports {
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil || val != corebridgeImportPath {
			continue
		}
		if imp.Name == nil {
			aliases["corebridge"] = true
			continue
		}
		if imp.Name.Name != "_" && imp.Name.Name != "." {
			aliases[imp.Name.Name] = true
		}
	}
	return aliases
}

func isGoTestFunc(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil {
		return false
	}
	return strings.HasPrefix(fn.Name.Name, "Test")
}

type symKind uint8

const (
	symOther symKind = iota
	symTesting
	symTestingSeq  // []*testing.T, [N]*testing.T, map[K]*testing.T
	symTestingChan // chan *testing.T
)

// symShadowed marks any locally shadowed identifier when lexicalScopeWalker
// runs in T3 headless-wrapper detection mode (non-zero sentinel).
const symShadowed = symTesting

func classifyTypeExpr(expr ast.Expr) symKind {
	if expr == nil {
		return symOther
	}
	expr = ast.Unparen(expr)
	if isTestingRunReceiverType(expr) {
		return symTesting
	}
	switch t := expr.(type) {
	case *ast.ArrayType:
		if isTestingRunReceiverType(ast.Unparen(t.Elt)) {
			return symTestingSeq
		}
	case *ast.Ellipsis:
		if isTestingRunReceiverType(ast.Unparen(t.Elt)) {
			return symTestingSeq
		}
	case *ast.MapType:
		if isTestingRunReceiverType(ast.Unparen(t.Value)) {
			return symTestingSeq
		}
	case *ast.ChanType:
		if isTestingRunReceiverType(ast.Unparen(t.Value)) {
			return symTestingChan
		}
	}
	return symOther
}

func classifyValueExpr(expr ast.Expr, vars map[string]symKind) symKind {
	if expr == nil {
		return symOther
	}
	switch e := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return vars[e.Name]
	case *ast.CompositeLit:
		return classifyTypeExpr(e.Type)
	case *ast.SliceExpr:
		if classifyValueExpr(e.X, vars) == symTestingSeq {
			return symTestingSeq
		}
	case *ast.IndexExpr:
		if classifyValueExpr(e.X, vars) == symTestingSeq {
			return symTesting
		}
	case *ast.UnaryExpr:
		if e.Op == token.ARROW && classifyValueExpr(e.X, vars) == symTestingChan {
			return symTesting
		}
	case *ast.TypeAssertExpr:
		if e.Type != nil {
			return classifyTypeExpr(e.Type)
		}
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && len(e.Args) >= 1 {
			switch id.Name {
			case "make":
				return classifyTypeExpr(e.Args[0])
			case "append":
				return classifyValueExpr(e.Args[0], vars)
			}
		}
	}
	return symOther
}

func testingFieldListKinds(fl *ast.FieldList, out map[string]symKind) {
	if fl == nil {
		return
	}
	for _, field := range fl.List {
		kind := classifyTypeExpr(field.Type)
		if kind == symOther {
			continue
		}
		for _, id := range field.Names {
			if id != nil && id.Name != "_" {
				out[id.Name] = kind
			}
		}
	}
}

func testingScopeKinds(ft *ast.FuncType) map[string]symKind {
	kinds := make(map[string]symKind)
	if ft == nil {
		return kinds
	}
	testingFieldListKinds(ft.Params, kinds)
	testingFieldListKinds(ft.Results, kinds)
	return kinds
}

func fieldListNames(fl *ast.FieldList) []string {
	if fl == nil {
		return nil
	}
	var names []string
	for _, field := range fl.List {
		for _, id := range field.Names {
			if id != nil && id.Name != "_" {
				names = append(names, id.Name)
			}
		}
	}
	return names
}

func allFuncScopeNames(recv *ast.FieldList, ft *ast.FuncType) []string {
	names := fieldListNames(recv)
	if ft == nil {
		return names
	}
	names = append(names, fieldListNames(ft.Params)...)
	return append(names, fieldListNames(ft.Results)...)
}

type lexicalScope struct {
	vars  map[string]symKind
	frame map[string]bool
}

func cloneKindMap(in map[string]symKind) map[string]symKind {
	if in == nil {
		return make(map[string]symKind)
	}
	return maps.Clone(in)
}

func newBlockScope(outer lexicalScope) lexicalScope {
	return lexicalScope{
		vars:  cloneKindMap(outer.vars),
		frame: make(map[string]bool),
	}
}

func newFuncRootScope(recv *ast.FieldList, ft *ast.FuncType, vars map[string]symKind) lexicalScope {
	frame := make(map[string]bool)
	for _, name := range allFuncScopeNames(recv, ft) {
		frame[name] = true
	}
	return lexicalScope{
		vars:  cloneKindMap(vars),
		frame: frame,
	}
}

func nextClosureTestingScope(outer lexicalScope, ft *ast.FuncType) lexicalScope {
	nestedVars := cloneKindMap(outer.vars)
	for _, name := range allFuncScopeNames(nil, ft) {
		delete(nestedVars, name)
	}
	maps.Copy(nestedVars, testingScopeKinds(ft))
	return newFuncRootScope(nil, ft, nestedVars)
}

// lexicalScopeWalker traverses a Go function body in lexical declaration order
// with block-scoped symbol shadowing, RHS-before-LHS snapshot evaluation, and
// Go same-block redeclaration semantics.
type lexicalScopeWalker struct {
	enterFuncLit bool
	onCall       func(call *ast.CallExpr, scope lexicalScope) bool
	onClosure    func(outer lexicalScope, ft *ast.FuncType) lexicalScope
	bindIdent    func(scope lexicalScope, name string, kind symKind, redeclAllowed bool)
	stopped      bool
}

func (w *lexicalScopeWalker) bindExpr(scope lexicalScope, expr ast.Expr, kind symKind, redeclAllowed bool) {
	if id, ok := expr.(*ast.Ident); ok && id.Name != "_" {
		w.bindIdent(scope, id.Name, kind, redeclAllowed)
	}
}

func (w *lexicalScopeWalker) walkStmts(stmts []ast.Stmt, scope lexicalScope) {
	for _, stmt := range stmts {
		if w.stopped {
			return
		}
		w.walkNode(stmt, scope)
	}
}

func (w *lexicalScopeWalker) walkExprs(exprs []ast.Expr, scope lexicalScope) {
	for _, expr := range exprs {
		if w.stopped {
			return
		}
		w.walkNode(expr, scope)
	}
}

func (w *lexicalScopeWalker) walkNode(node ast.Node, scope lexicalScope) {
	if node == nil || w.stopped {
		return
	}
	switch n := node.(type) {
	case *ast.BlockStmt:
		w.walkStmts(n.List, newBlockScope(scope))
	case *ast.AssignStmt:
		w.walkAssignStmt(n, scope)
	case *ast.DeclStmt:
		w.walkDeclStmt(n, scope)
	case *ast.IfStmt:
		w.walkIfStmt(n, scope)
	case *ast.ForStmt:
		w.walkForStmt(n, scope)
	case *ast.RangeStmt:
		w.walkRangeStmt(n, scope)
	case *ast.SwitchStmt:
		w.walkSwitchStmt(n, scope)
	case *ast.TypeSwitchStmt:
		w.walkTypeSwitchStmt(n, scope)
	case *ast.SelectStmt:
		w.walkNode(n.Body, newBlockScope(scope))
	case *ast.CaseClause:
		caseScope := newBlockScope(scope)
		w.walkExprs(n.List, caseScope)
		w.walkStmts(n.Body, caseScope)
	case *ast.CommClause:
		commScope := newBlockScope(scope)
		w.walkNode(n.Comm, commScope)
		w.walkStmts(n.Body, commScope)
	case *ast.FuncLit:
		if w.enterFuncLit && n.Body != nil {
			w.walkStmts(n.Body.List, w.onClosure(scope, n.Type))
		}
	case *ast.CallExpr:
		if !w.onCall(n, scope) {
			w.stopped = true
			return
		}
		w.walkNode(n.Fun, scope)
		w.walkExprs(n.Args, scope)
	default:
		w.walkChildren(node, scope)
	}
}

func (w *lexicalScopeWalker) walkAssignStmt(n *ast.AssignStmt, scope lexicalScope) {
	w.walkExprs(n.Rhs, scope)
	if n.Tok != token.DEFINE {
		w.walkExprs(n.Lhs, scope)
		return
	}
	// Evaluate all RHS binding kinds against the pre-declaration scope snapshot
	// before applying any LHS bindings (Go parallel short-var-decl semantics).
	rhsKinds := make([]symKind, len(n.Lhs))
	if len(n.Lhs) == len(n.Rhs) {
		for i, rhs := range n.Rhs {
			rhsKinds[i] = classifyValueExpr(rhs, scope.vars)
		}
	} else if len(n.Rhs) == 1 && len(n.Lhs) == 2 {
		// Comma-ok forms like sub, ok := m[k] or sub, ok := <-ch.
		rhsKinds[0] = classifyValueExpr(n.Rhs[0], scope.vars)
	}
	for i, lhs := range n.Lhs {
		w.bindExpr(scope, lhs, rhsKinds[i], true)
	}
}

func (w *lexicalScopeWalker) walkDeclStmt(n *ast.DeclStmt, scope lexicalScope) {
	gen, ok := n.Decl.(*ast.GenDecl)
	if !ok {
		return
	}
	for _, spec := range gen.Specs {
		switch sp := spec.(type) {
		case *ast.ValueSpec:
			w.walkExprs(sp.Values, scope)
			explicitKind := classifyTypeExpr(sp.Type)
			rhsKinds := make([]symKind, len(sp.Names))
			if sp.Type != nil {
				for i := range sp.Names {
					rhsKinds[i] = explicitKind
				}
			} else if len(sp.Names) == len(sp.Values) {
				for i, val := range sp.Values {
					rhsKinds[i] = classifyValueExpr(val, scope.vars)
				}
			} else if len(sp.Values) == 1 && len(sp.Names) == 2 {
				rhsKinds[0] = classifyValueExpr(sp.Values[0], scope.vars)
			}
			for i, id := range sp.Names {
				w.bindExpr(scope, id, rhsKinds[i], false)
			}
		case *ast.TypeSpec:
			w.bindExpr(scope, sp.Name, symOther, false)
			w.walkNode(sp.Type, scope)
		}
	}
}

func (w *lexicalScopeWalker) walkIfStmt(n *ast.IfStmt, scope lexicalScope) {
	ifScope := newBlockScope(scope)
	w.walkNode(n.Init, ifScope)
	w.walkNode(n.Cond, ifScope)
	w.walkNode(n.Body, ifScope)
	w.walkNode(n.Else, ifScope)
}

func (w *lexicalScopeWalker) walkForStmt(n *ast.ForStmt, scope lexicalScope) {
	forScope := newBlockScope(scope)
	w.walkNode(n.Init, forScope)
	w.walkNode(n.Cond, forScope)
	w.walkNode(n.Post, forScope)
	w.walkNode(n.Body, forScope)
}

func (w *lexicalScopeWalker) walkRangeStmt(n *ast.RangeStmt, scope lexicalScope) {
	rangeScope := newBlockScope(scope)
	w.walkNode(n.X, rangeScope)
	if n.Tok == token.DEFINE {
		xKind := classifyValueExpr(n.X, rangeScope.vars)
		keyKind, valKind := symOther, symOther
		switch xKind {
		case symTestingChan:
			keyKind = symTesting
		case symTestingSeq:
			valKind = symTesting
		case symOther, symTesting:
		}
		w.bindExpr(rangeScope, n.Key, keyKind, true)
		w.bindExpr(rangeScope, n.Value, valKind, true)
	} else {
		w.walkNode(n.Key, rangeScope)
		w.walkNode(n.Value, rangeScope)
	}
	w.walkNode(n.Body, rangeScope)
}

func (w *lexicalScopeWalker) walkSwitchStmt(n *ast.SwitchStmt, scope lexicalScope) {
	swScope := newBlockScope(scope)
	w.walkNode(n.Init, swScope)
	w.walkNode(n.Tag, swScope)
	w.walkNode(n.Body, swScope)
}

func (w *lexicalScopeWalker) walkTypeSwitchStmt(n *ast.TypeSwitchStmt, scope lexicalScope) {
	swScope := newBlockScope(scope)
	w.walkNode(n.Init, swScope)
	var boundLHS ast.Expr
	if assign, ok := n.Assign.(*ast.AssignStmt); ok && assign.Tok == token.DEFINE {
		w.walkExprs(assign.Rhs, swScope)
		if len(assign.Lhs) == 1 {
			boundLHS = assign.Lhs[0]
		}
	} else {
		w.walkNode(n.Assign, swScope)
	}
	if n.Body == nil {
		return
	}
	for _, stmt := range n.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			w.walkNode(stmt, swScope)
			continue
		}
		caseScope := newBlockScope(swScope)
		w.walkExprs(cc.List, caseScope)
		caseKind := symOther
		if len(cc.List) == 1 {
			caseKind = classifyTypeExpr(cc.List[0])
		}
		w.bindExpr(caseScope, boundLHS, caseKind, false)
		w.walkStmts(cc.Body, caseScope)
	}
}

func (w *lexicalScopeWalker) walkChildren(node ast.Node, scope lexicalScope) {
	ast.Inspect(node, func(child ast.Node) bool {
		if child == nil || w.stopped {
			return false
		}
		if child == node {
			return true
		}
		w.walkNode(child, scope)
		return false
	})
}

func collectSubtestLiterals(fset *token.FileSet, enclosing string, recv *ast.FieldList, ft *ast.FuncType, body *ast.BlockStmt, s *testFileSummary) {
	if body == nil {
		return
	}
	w := &lexicalScopeWalker{
		enterFuncLit: true,
		onClosure:    nextClosureTestingScope,
		bindIdent: func(scope lexicalScope, name string, kind symKind, redeclAllowed bool) {
			if redeclAllowed && scope.frame[name] {
				return
			}
			scope.frame[name] = true
			if kind != symOther {
				scope.vars[name] = kind
			} else {
				delete(scope.vars, name)
			}
		},
		onCall: func(call *ast.CallExpr, scope lexicalScope) bool {
			if len(scope.vars) == 0 || len(call.Args) != 2 || !isTestingRunCall(call.Fun, scope.vars) {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil || val == "" {
				return true
			}
			line := fset.Position(lit.Pos()).Line
			s.subtests = append(s.subtests, subtestLoc{enclosing: enclosing, name: val, line: line})
			s.subtestCounts[subtestKey{enclosing: enclosing, name: val}]++
			return true
		},
	}
	w.walkStmts(body.List, newFuncRootScope(recv, ft, testingScopeKinds(ft)))
}

func isTestingRunCall(fun ast.Expr, testingIdents map[string]symKind) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" {
		return false
	}
	return classifyValueExpr(sel.X, testingIdents) == symTesting
}

func isHeadlessHelperWrapper(fn *ast.FuncDecl, cbAliases map[string]bool) bool {
	if fn.Recv != nil || fn.Body == nil || ast.IsExported(fn.Name.Name) || !hasTestingParam(fn.Type) {
		return false
	}
	shadowed := make(map[string]symKind)
	for _, name := range allFuncScopeNames(nil, fn.Type) {
		shadowed[name] = symShadowed
	}
	callsHeadless := false
	w := &lexicalScopeWalker{
		enterFuncLit: false,
		bindIdent: func(scope lexicalScope, name string, _ symKind, redeclAllowed bool) {
			if redeclAllowed && scope.frame[name] {
				return
			}
			scope.frame[name] = true
			scope.vars[name] = symShadowed
		},
		onCall: func(call *ast.CallExpr, scope lexicalScope) bool {
			if isDirectHeadlessCall(call.Fun, cbAliases, scope.vars) {
				callsHeadless = true
				return false
			}
			return true
		},
	}
	w.walkStmts(fn.Body.List, newFuncRootScope(nil, fn.Type, shadowed))
	return callsHeadless
}

func isDirectHeadlessCall(fun ast.Expr, cbAliases map[string]bool, shadowed map[string]symKind) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "newHeadlessCore" && shadowed[f.Name] == symOther
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		return ok && f.Sel.Name == "NewHeadless" && cbAliases[pkg.Name] && shadowed[pkg.Name] == symOther
	default:
		return false
	}
}

func hasTestingParam(ft *ast.FuncType) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	for _, field := range ft.Params.List {
		if isTestingHarnessParamType(field.Type) {
			return true
		}
	}
	return false
}

func isTestingRunReceiverType(expr ast.Expr) bool {
	return isTestingSelectorType(expr, "T") || isTestingSelectorType(expr, "B")
}

func isTestingHarnessParamType(expr ast.Expr) bool {
	return isTestingSelectorType(expr, "T") || isTestingSelectorType(expr, "TB")
}

func isTestingSelectorType(expr ast.Expr, typeName string) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "testing" && sel.Sel.Name == typeName
}

func collectStructDeclLines(fset *token.FileSet, file *ast.File) map[string]int {
	structs := make(map[string]int)
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			if _, isStruct := ts.Type.(*ast.StructType); isStruct {
				structs[ts.Name.Name] = fset.Position(ts.Pos()).Line
			}
		}
	}
	return structs
}

func receiverBaseIdent(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func isSamePackageBefore(pc parsedTestCandidate) bool {
	if pc.before == nil || pc.after == nil {
		return false
	}
	return path.Dir(pc.candidate.beforePath) == path.Dir(pc.candidate.afterPath) &&
		pc.before.pkgName == pc.after.pkgName
}

func getOrCreatePkgPool(pools map[pkgTestKey]*pkgBeforePool, key pkgTestKey) *pkgBeforePool {
	p := pools[key]
	if p == nil {
		p = &pkgBeforePool{
			funcs:    make(map[string]int),
			subtests: make(map[string]int),
			wrappers: make(map[string]int),
			fakes:    make(map[string]int),
		}
		pools[key] = p
	}
	return p
}

func comparePackageTestHygiene(repoRoot string, parsed []parsedTestCandidate, rep *analysisReport) {
	pools := buildPkgBeforePools(parsed)
	remainingSubtests := make([]map[subtestKey]int, len(parsed))

	for i, pc := range parsed {
		if pc.candidate.deleted || pc.after == nil || !isSamePackageBefore(pc) {
			continue
		}
		remainingSubtests[i] = maps.Clone(pc.before.subtestCounts)
		key := pkgTestKey{dir: path.Dir(pc.candidate.afterPath), pkgName: pc.after.pkgName}
		consumeInPlaceBefore(pc, remainingSubtests[i], getOrCreatePkgPool(pools, key))
	}

	for i, pc := range parsed {
		if pc.candidate.deleted || pc.after == nil {
			continue
		}
		if pc.candidate.newPath {
			if reason, hit := matchProcessTestFilename(pc.candidate.afterPath); hit {
				rep.addTestIssue(testIssue{
					file:     pc.candidate.afterPath,
					line:     1,
					symbol:   path.Base(pc.candidate.afterPath),
					rule:     "T1-filename",
					detail:   fmt.Sprintf("FAIL (%s; name test file by behavior domain)", reason),
					severity: "FAIL",
				})
			}
		}
		samePkgBefore := isSamePackageBefore(pc)
		key := pkgTestKey{dir: path.Dir(pc.candidate.afterPath), pkgName: pc.after.pkgName}
		pool := getOrCreatePkgPool(pools, key)
		compareAddedTestFuncs(pc, samePkgBefore, pool, rep)
		compareAddedSubtests(pc, remainingSubtests[i], pool, rep)
		compareSharedTestBaseHints(repoRoot, pc, samePkgBefore, pool, rep)
	}
}

func buildPkgBeforePools(parsed []parsedTestCandidate) map[pkgTestKey]*pkgBeforePool {
	pools := make(map[pkgTestKey]*pkgBeforePool)
	for _, pc := range parsed {
		if pc.before == nil {
			continue
		}
		key := pkgTestKey{dir: path.Dir(pc.candidate.beforePath), pkgName: pc.before.pkgName}
		pool := getOrCreatePkgPool(pools, key)
		for _, fn := range pc.before.testFuncs {
			pool.funcs[fn.name]++
		}
		for _, sub := range pc.before.subtests {
			pool.subtests[sub.name]++
		}
		for _, w := range pc.before.headlessWrappers {
			pool.wrappers[w.name]++
		}
		for _, f := range pc.before.largeFakes {
			pool.fakes[f.name]++
		}
	}
	return pools
}

func consumeInPlaceBefore(pc parsedTestCandidate, fileBeforeSubtests map[subtestKey]int, pool *pkgBeforePool) {
	for _, fn := range pc.after.testFuncs {
		if pc.before.testFuncSet[fn.name] {
			decrementPool(pool.funcs, fn.name)
		}
	}
	localSubs := maps.Clone(fileBeforeSubtests)
	for _, sub := range pc.after.subtests {
		key := subtestKey{enclosing: sub.enclosing, name: sub.name}
		if localSubs[key] > 0 {
			localSubs[key]--
			decrementPool(pool.subtests, sub.name)
		}
	}
	for _, w := range pc.after.headlessWrappers {
		if pc.before.headlessWrapperSet[w.name] {
			decrementPool(pool.wrappers, w.name)
		}
	}
	for _, f := range pc.after.largeFakes {
		if pc.before.largeFakeSet[f.name] {
			decrementPool(pool.fakes, f.name)
		}
	}
}

func decrementPool(m map[string]int, key string) {
	if m[key] > 0 {
		m[key]--
	}
}

func compareAddedTestFuncs(pc parsedTestCandidate, samePkgBefore bool, pool *pkgBeforePool, rep *analysisReport) {
	for _, fn := range pc.after.testFuncs {
		if samePkgBefore && pc.before.testFuncSet[fn.name] {
			continue
		}
		if pool.funcs[fn.name] > 0 {
			pool.funcs[fn.name]--
			continue
		}
		if reason, hit := matchProcessTestFuncName(fn.name); hit {
			rep.addTestIssue(testIssue{
				file:     pc.candidate.afterPath,
				line:     fn.line,
				symbol:   fn.name,
				rule:     "T2-func",
				detail:   fmt.Sprintf("FAIL (%s; describe behavior invariant)", reason),
				severity: "FAIL",
			})
		}
	}
}

func compareAddedSubtests(pc parsedTestCandidate, remainingBefore map[subtestKey]int, pool *pkgBeforePool, rep *analysisReport) {
	for _, sub := range pc.after.subtests {
		key := subtestKey{enclosing: sub.enclosing, name: sub.name}
		if remainingBefore[key] > 0 {
			remainingBefore[key]--
			continue
		}
		if pool.subtests[sub.name] > 0 {
			pool.subtests[sub.name]--
			continue
		}
		if reason, hit := matchProcessSubtestName(sub.name); hit {
			rep.addTestIssue(testIssue{
				file:     pc.candidate.afterPath,
				line:     sub.line,
				symbol:   sub.enclosing + "/" + sub.name,
				rule:     "T2-subtest",
				detail:   fmt.Sprintf("FAIL (%s; describe behavior case)", reason),
				severity: "FAIL",
			})
		}
	}
}

func compareSharedTestBaseHints(repoRoot string, pc parsedTestCandidate, samePkgBefore bool, pool *pkgBeforePool, rep *analysisReport) {
	relPath := pc.candidate.afterPath
	base := path.Base(relPath)
	pkgDir := filepath.Join(repoRoot, filepath.Dir(filepath.FromSlash(relPath)))

	if base != testHarnessFileName && samePackageTestFileExists(filepath.Join(pkgDir, testHarnessFileName), pc.after.pkgName) {
		for _, w := range pc.after.headlessWrappers {
			if samePkgBefore && pc.before.headlessWrapperSet[w.name] {
				continue
			}
			if pool.wrappers[w.name] > 0 {
				pool.wrappers[w.name]--
				continue
			}
			rep.addTestIssue(testIssue{
				file:     relPath,
				line:     w.line,
				symbol:   w.name,
				rule:     "T3-harness",
				detail:   fmt.Sprintf("WARN (prefer shared newTestCore in %s)", testHarnessFileName),
				severity: "WARN",
			})
		}
	}

	if base != testFakesFileName && samePackageTestFileExists(filepath.Join(pkgDir, testFakesFileName), pc.after.pkgName) {
		for _, f := range pc.after.largeFakes {
			if samePkgBefore && pc.before.largeFakeSet[f.name] {
				continue
			}
			if pool.fakes[f.name] > 0 {
				pool.fakes[f.name]--
				continue
			}
			rep.addTestIssue(testIssue{
				file:     relPath,
				line:     f.line,
				symbol:   f.name,
				rule:     "T3-fake",
				detail:   fmt.Sprintf("WARN (%d methods; consider reusing shared fake in %s)", f.methods, testFakesFileName),
				severity: "WARN",
			})
		}
	}
}

func samePackageTestFileExists(filePath, wantPkg string) bool {
	if wantPkg == "" {
		return false
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, nil, parser.PackageClauseOnly)
	if err != nil {
		return false
	}
	return file.Name != nil && file.Name.Name == wantPkg
}
