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
	reTokRound         = regexp.MustCompile(`^r[0-9]+$`)
	reTokRoundWord     = regexp.MustCompile(`^round[0-9]+$`)
	reTokDecision      = regexp.MustCompile(`^d[0-9]{4}$`)
	reTokFourDigits    = regexp.MustCompile(`^[0-9]{4}$`)
	reTokDigitsOnly    = regexp.MustCompile(`^[0-9]+$`)
	reTokADR           = regexp.MustCompile(`^adr[0-9]+$`)
	reTokStage         = regexp.MustCompile(`^stage[0-9]+[a-z0-9]*$`)
	reTokPhaseDelivery = regexp.MustCompile(`^phase[0-9]+[a-z][a-z0-9]*$`)
	reTokRouteWave     = regexp.MustCompile(`^(?:route|wave)[0-9]+$`)
	reTokNumSuffix     = regexp.MustCompile(`^[0-9]+[a-z0-9]*$`)
	reTokMilestoneM    = regexp.MustCompile(`^m[0-9]+$`)
	reTokMilestoneSub  = regexp.MustCompile(`^M[0-9]+[a-c][0-9]*$`)
	reTokMilestoneFile = regexp.MustCompile(`^m[0-9]+[a-c][0-9]*$`)
	reTokPriority      = regexp.MustCompile(`^p[0-2]$`)
	reTokAnyPriority   = regexp.MustCompile(`^p[0-9]+$`)
)

var graphicsR8Context = map[string]bool{
	"mask": true, "masks": true, "tex": true, "texture": true, "textures": true,
	"format": true, "surface": true, "glyph": true, "glyphs": true, "atlas": true,
	"channel": true, "buffer": true, "alpha": true, "unorm": true, "pixel": true,
	"pixels": true, "image": true, "a8": true,
	"gpu": true, "render": true, "renderer": true, "raster": true,
	"sampling": true, "sampler": true,
}

var strongBezierContext = map[string]bool{
	"bezier": true, "cubic": true, "quad": true, "quadratic": true,
	"spline": true, "control": true, "ctrl": true, "p3": true,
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
	for _, tok := range tokens {
		if graphicsR8Context[strings.ToLower(tok)] {
			return true
		}
	}
	return false
}

func hasStrongBezierContext(tokens []string) bool {
	for _, tok := range tokens {
		if strongBezierContext[strings.ToLower(tok)] {
			return true
		}
	}
	return false
}

func isRadiusContext(tokens []string, idx int) bool {
	if idx+1 >= len(tokens) {
		return false
	}
	next := strings.ToLower(tokens[idx+1])
	return next == "radius" || next == "radii"
}

func isAllowedRoundToken(tokens, ctxTokens []string, idx int, tok string) bool {
	if tok == "r8" && (hasGraphicsR8Context(tokens) || hasGraphicsR8Context(ctxTokens)) {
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
	return reTokMilestoneM.MatchString(tok) && idx+1 < len(tokens) && reTokNumSuffix.MatchString(strings.ToLower(tokens[idx+1]))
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
	stem := strings.ToLower(strings.TrimSuffix(base, "_test.go"))
	tokens := strings.Split(stem, "_")
	dirTokens := strings.Split(strings.ToLower(path.Dir(relPath)), "/")
	for i, tok := range tokens {
		if tok == "" {
			continue
		}
		if reason, hit := matchCommonProcessToken(tokens, dirTokens, i, tok, tok, true); hit {
			return reason, true
		}
		if isProcessFilenameWord(tok) {
			return fmt.Sprintf("process bucket token %q", tok), true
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
		if reason, hit := matchCommonProcessToken(tokens, nil, i, raw, tok, false); hit {
			return reason, true
		}
		if reason, hit := matchProcessBucketToken(tokens, i, tok); hit {
			return reason, true
		}
	}
	return "", false
}

func matchCommonProcessToken(tokens, ctxTokens []string, idx int, raw, tok string, isFilename bool) (string, bool) {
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
		if isAllowedRoundToken(tokens, ctxTokens, idx, tok) {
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
	case reTokRouteWave.MatchString(tok):
		return fmt.Sprintf("process route/wave tag %q", raw), true
	case isMilestonePair(tokens, idx, tok):
		return fmt.Sprintf("milestone tag %q", raw+"_"+tokens[idx+1]), true
	case isPreMilestonePair(tokens, idx, tok):
		return fmt.Sprintf("pre-milestone tag %q", raw+"_"+tokens[idx+1]), true
	case isFilename && reTokMilestoneFile.MatchString(tok):
		return fmt.Sprintf("milestone tag %q", raw), true
	case !isFilename && reTokMilestoneSub.MatchString(raw):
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
			if recvName := receiverBaseIdent(fn.Recv); recvName != "" {
				methodCounts[recvName]++
			}
			continue
		}
		line := fset.Position(fn.Pos()).Line
		name := fn.Name.Name
		if isGoTestFunc(fn) {
			s.testFuncs = append(s.testFuncs, testFuncLoc{name: name, line: line})
			s.testFuncSet[name] = true
			collectSubtestLiterals(fset, name, fn.Body, testingParamNames(fn.Type), s)
			continue
		}
		collectSubtestLiterals(fset, name, fn.Body, testingParamNames(fn.Type), s)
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

func testingParamNames(ft *ast.FuncType) map[string]bool {
	names := make(map[string]bool)
	if ft == nil || ft.Params == nil {
		return names
	}
	for _, field := range ft.Params.List {
		if !isTestingRunReceiverType(field.Type) {
			continue
		}
		for _, id := range field.Names {
			if id != nil && id.Name != "_" {
				names[id.Name] = true
			}
		}
	}
	return names
}

func allParamNames(ft *ast.FuncType) []string {
	if ft == nil || ft.Params == nil {
		return nil
	}
	var names []string
	for _, field := range ft.Params.List {
		for _, id := range field.Names {
			if id != nil && id.Name != "_" {
				names = append(names, id.Name)
			}
		}
	}
	return names
}

func nextClosureTestingScope(outer map[string]bool, ft *ast.FuncType) map[string]bool {
	nested := maps.Clone(outer)
	if nested == nil {
		nested = make(map[string]bool)
	}
	for _, p := range allParamNames(ft) {
		delete(nested, p)
	}
	maps.Copy(nested, testingParamNames(ft))
	return nested
}

func collectSubtestLiterals(fset *token.FileSet, enclosing string, node ast.Node, testingIdents map[string]bool, s *testFileSummary) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			collectSubtestLiterals(fset, enclosing, lit.Body, nextClosureTestingScope(testingIdents, lit.Type), s)
			return false
		}
		if len(testingIdents) == 0 {
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if !isTestingRunCall(call.Fun, testingIdents) {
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
	})
}

func isTestingRunCall(fun ast.Expr, testingIdents map[string]bool) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" {
		return false
	}
	recv, ok := sel.X.(*ast.Ident)
	return ok && testingIdents[recv.Name]
}

func isHeadlessHelperWrapper(fn *ast.FuncDecl, cbAliases map[string]bool) bool {
	if fn.Recv != nil || fn.Body == nil || ast.IsExported(fn.Name.Name) || !hasTestingParam(fn.Type) {
		return false
	}
	shadowed := collectLocalShadowNames(fn)
	callsHeadless := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if callsHeadless {
			return false
		}
		if _, isClosure := n.(*ast.FuncLit); isClosure {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if isDirectHeadlessCall(call.Fun, cbAliases, shadowed) {
			callsHeadless = true
			return false
		}
		return true
	})
	return callsHeadless
}

func collectLocalShadowNames(fn *ast.FuncDecl) map[string]bool {
	shadowed := make(map[string]bool)
	for _, p := range allParamNames(fn.Type) {
		shadowed[p] = true
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if _, isClosure := n.(*ast.FuncLit); isClosure {
			return false
		}
		recordShadowingNode(n, shadowed)
		return true
	})
	return shadowed
}

func recordShadowingNode(n ast.Node, shadowed map[string]bool) {
	switch stmt := n.(type) {
	case *ast.AssignStmt:
		if stmt.Tok != token.DEFINE {
			return
		}
		for _, lhs := range stmt.Lhs {
			if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
				shadowed[id.Name] = true
			}
		}
	case *ast.ValueSpec:
		for _, id := range stmt.Names {
			if id != nil && id.Name != "_" {
				shadowed[id.Name] = true
			}
		}
	}
}

func isDirectHeadlessCall(fun ast.Expr, cbAliases, shadowed map[string]bool) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "newHeadlessCore" && !shadowed[f.Name]
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		return ok && f.Sel.Name == "NewHeadless" && cbAliases[pkg.Name] && !shadowed[pkg.Name]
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
