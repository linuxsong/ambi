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
	reTokPriority      = regexp.MustCompile(`^p[0-2]$`)
)

var graphicsR8Context = map[string]bool{
	"mask": true, "masks": true, "tex": true, "texture": true, "textures": true,
	"format": true, "surface": true, "glyph": true, "glyphs": true, "atlas": true,
	"channel": true, "buffer": true, "alpha": true, "unorm": true, "pixel": true,
	"pixels": true, "image": true, "a8": true,
}

var bezierPointContext = map[string]bool{
	"bezier": true, "cubic": true, "quad": true, "quadratic": true,
	"curve": true, "curves": true, "control": true, "ctrl": true,
	"spline": true, "segment": true, "vertex": true, "vertices": true,
	"point": true, "points": true, "p3": true, "path": true, "arc": true,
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

func hasBezierPointContext(tokens []string) bool {
	for _, tok := range tokens {
		if bezierPointContext[strings.ToLower(tok)] {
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

func isAllowedRoundToken(tokens []string, idx int, tok string) bool {
	if tok == "r8" && hasGraphicsR8Context(tokens) {
		return true
	}
	return isRadiusContext(tokens, idx)
}

// matchProcessTestFilename reports whether a *_test.go path uses process-oriented
// naming (review rounds, decision/ADR numbers, delivery stages, milestones, or
// generic closure/regression buckets) instead of a behavior domain name.
func matchProcessTestFilename(relPath string) (string, bool) {
	base := path.Base(relPath)
	if !strings.HasSuffix(base, "_test.go") {
		return "", false
	}
	stem := strings.ToLower(strings.TrimSuffix(base, "_test.go"))
	tokens := strings.Split(stem, "_")
	for i, tok := range tokens {
		if tok == "" {
			continue
		}
		if reason, hit := matchFilenameToken(tokens, i, tok); hit {
			return reason, true
		}
	}
	return "", false
}

func isSplitDecisionID(tokens []string, idx int, tok string) bool {
	return tok == "d" && idx+1 < len(tokens) && reTokFourDigits.MatchString(tokens[idx+1])
}

func isSplitADRID(tokens []string, idx int, tok string) bool {
	return tok == "adr" && idx+1 < len(tokens) && reTokDigitsOnly.MatchString(tokens[idx+1])
}

func matchFilenameToken(tokens []string, idx int, tok string) (string, bool) {
	switch {
	case reTokRound.MatchString(tok):
		if isAllowedRoundToken(tokens, idx, tok) {
			return "", false
		}
		return fmt.Sprintf("process round token %q", tok), true
	case reTokRoundWord.MatchString(tok):
		return fmt.Sprintf("process round token %q", tok), true
	case reTokDecision.MatchString(tok):
		return fmt.Sprintf("decision ID token %q (put D-number in comments)", tok), true
	case isSplitDecisionID(tokens, idx, tok):
		return fmt.Sprintf("decision ID token %q (put D-number in comments)", tok+"_"+tokens[idx+1]), true
	case reTokADR.MatchString(tok):
		return fmt.Sprintf("ADR ID token %q (put ADR-number in comments)", tok), true
	case isSplitADRID(tokens, idx, tok):
		return fmt.Sprintf("ADR ID token %q (put ADR-number in comments)", tok+"_"+tokens[idx+1]), true
	case reTokStage.MatchString(tok):
		return fmt.Sprintf("delivery stage token %q", tok), true
	case reTokPhaseDelivery.MatchString(tok):
		return fmt.Sprintf("delivery phase token %q", tok), true
	case reTokRouteWave.MatchString(tok):
		return fmt.Sprintf("process route/wave token %q", tok), true
	case isProcessFilenameWord(tok):
		return fmt.Sprintf("process bucket token %q", tok), true
	case tok == "pre" && idx+1 < len(tokens) && reTokNumSuffix.MatchString(tokens[idx+1]):
		return fmt.Sprintf("pre-milestone token %q", tok+"_"+tokens[idx+1]), true
	case reTokMilestoneM.MatchString(tok) && idx+1 < len(tokens) && reTokNumSuffix.MatchString(tokens[idx+1]):
		return fmt.Sprintf("milestone token %q", tok+"_"+tokens[idx+1]), true
	default:
		return "", false
	}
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
// review rounds, ticket severities, decision/ADR numbers, or stage tags.
func matchProcessTestFuncName(name string) (string, bool) {
	if !strings.HasPrefix(name, "Test") || len(name) == len("Test") {
		return "", false
	}
	tokens := splitIdentTokens(name[len("Test"):])
	for i, raw := range tokens {
		tok := strings.ToLower(raw)
		if reason, hit := matchCommonProcessToken(tokens, i, raw, tok); hit {
			return reason, true
		}
		if reason, hit := matchTestFuncBucketToken(tokens, i, tok); hit {
			return reason, true
		}
	}
	return "", false
}

// matchProcessSubtestName reports whether a literal t.Run("...") subtest name
// carries review tickets, round tags, decision/ADR numbers, or stage/milestone tags.
func matchProcessSubtestName(name string) (string, bool) {
	tokens := splitSubtestTokens(name)
	for i, raw := range tokens {
		tok := strings.ToLower(raw)
		if reason, hit := matchCommonProcessToken(tokens, i, raw, tok); hit {
			return reason, true
		}
		if reason, hit := matchSubtestOnlyToken(tokens, i, raw, tok); hit {
			return reason, true
		}
	}
	return "", false
}

func matchCommonProcessToken(tokens []string, idx int, raw, tok string) (string, bool) {
	switch {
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
		if hasBezierPointContext(tokens) {
			return "", false
		}
		return fmt.Sprintf("review severity tag %q", raw), true
	case reTokStage.MatchString(tok):
		return fmt.Sprintf("delivery stage tag %q", raw), true
	case reTokPhaseDelivery.MatchString(tok):
		return fmt.Sprintf("delivery phase tag %q", raw), true
	case reTokRouteWave.MatchString(tok):
		return fmt.Sprintf("process route/wave tag %q", raw), true
	case reTokMilestoneM.MatchString(tok) && idx+1 < len(tokens) && reTokNumSuffix.MatchString(strings.ToLower(tokens[idx+1])):
		return fmt.Sprintf("milestone tag %q", raw+"_"+tokens[idx+1]), true
	case tok == "smell" && idx > 0 && strings.EqualFold(tokens[idx-1], "patch"):
		return "review tag \"patch_smell\"", true
	default:
		return "", false
	}
}

func matchTestFuncBucketToken(tokens []string, idx int, tok string) (string, bool) {
	isLast := idx == len(tokens)-1
	switch {
	case tok == "regressions":
		return fmt.Sprintf("generic bucket %q", tokens[idx]), true
	case (tok == "regression" || tok == "regress") && isLast:
		return fmt.Sprintf("generic bucket suffix %q", tokens[idx]), true
	case tok == "closure" && isProcessClosureFuncToken(tokens, idx):
		return fmt.Sprintf("process tag %q", tokens[idx]), true
	case tok == "converge" && isLast:
		return fmt.Sprintf("process suffix %q", tokens[idx]), true
	default:
		return "", false
	}
}

func isProcessClosureFuncToken(tokens []string, idx int) bool {
	if idx == len(tokens)-1 {
		return true
	}
	if idx == 0 {
		return false
	}
	prev := strings.ToLower(tokens[idx-1])
	return prev == "final" || prev == "deep"
}

func matchSubtestOnlyToken(tokens []string, idx int, raw, tok string) (string, bool) {
	if reTokMilestoneSub.MatchString(raw) {
		return fmt.Sprintf("milestone tag %q", raw), true
	}
	if tok == "patchsmell" {
		return "review tag \"patch_smell\"", true
	}
	if tok == "pre" && idx+1 < len(tokens) && reTokNumSuffix.MatchString(strings.ToLower(tokens[idx+1])) {
		return fmt.Sprintf("pre-milestone tag %q", raw+"_"+tokens[idx+1]), true
	}
	return "", false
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

func collectSubtestLiterals(fset *token.FileSet, enclosing string, node ast.Node, testingIdents map[string]bool, s *testFileSummary) {
	if node == nil || len(testingIdents) == 0 {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok {
			nested := maps.Clone(testingIdents)
			maps.Copy(nested, testingParamNames(lit.Type))
			collectSubtestLiterals(fset, enclosing, lit.Body, nested, s)
			return false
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
	if fn.Recv != nil || fn.Body == nil {
		return false
	}
	name := fn.Name.Name
	if ast.IsExported(name) {
		return false
	}
	if !hasTestingParam(fn.Type) {
		return false
	}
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
		if isDirectHeadlessCall(call.Fun, cbAliases) {
			callsHeadless = true
			return false
		}
		return true
	})
	return callsHeadless
}

func isDirectHeadlessCall(fun ast.Expr, cbAliases map[string]bool) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name == "newHeadlessCore"
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		return ok && f.Sel.Name == "NewHeadless" && cbAliases[pkg.Name]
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

func comparePackageTestHygiene(repoRoot string, parsed []parsedTestCandidate, rep *analysisReport) {
	byDir := make(map[string][]parsedTestCandidate)
	for _, pc := range parsed {
		dir := path.Dir(pc.candidate.afterPath)
		byDir[dir] = append(byDir[dir], pc)
	}
	for _, group := range byDir {
		compareDirTestHygiene(repoRoot, group, rep)
	}
}

func compareDirTestHygiene(repoRoot string, group []parsedTestCandidate, rep *analysisReport) {
	pool := buildPkgBeforePool(group)
	remainingSubtests := make([]map[subtestKey]int, len(group))
	for i, pc := range group {
		if pc.candidate.deleted || pc.after == nil {
			continue
		}
		if pc.before != nil {
			remainingSubtests[i] = maps.Clone(pc.before.subtestCounts)
		}
		consumeInPlaceBefore(pc, remainingSubtests[i], &pool)
	}

	for i, pc := range group {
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
		compareAddedTestFuncs(pc, &pool, rep)
		compareAddedSubtests(pc, remainingSubtests[i], &pool, rep)
		compareSharedTestBaseHints(repoRoot, pc, &pool, rep)
	}
}

func buildPkgBeforePool(group []parsedTestCandidate) pkgBeforePool {
	pool := pkgBeforePool{
		funcs:    make(map[string]int),
		subtests: make(map[string]int),
		wrappers: make(map[string]int),
		fakes:    make(map[string]int),
	}
	for _, pc := range group {
		if pc.before == nil {
			continue
		}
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
	return pool
}

func consumeInPlaceBefore(pc parsedTestCandidate, fileBeforeSubtests map[subtestKey]int, pool *pkgBeforePool) {
	if pc.before == nil {
		return
	}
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

func compareAddedTestFuncs(pc parsedTestCandidate, pool *pkgBeforePool, rep *analysisReport) {
	for _, fn := range pc.after.testFuncs {
		if pc.before != nil && pc.before.testFuncSet[fn.name] {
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

func compareSharedTestBaseHints(repoRoot string, pc parsedTestCandidate, pool *pkgBeforePool, rep *analysisReport) {
	relPath := pc.candidate.afterPath
	base := path.Base(relPath)
	pkgDir := filepath.Join(repoRoot, filepath.Dir(filepath.FromSlash(relPath)))

	if base != testHarnessFileName && samePackageTestFileExists(filepath.Join(pkgDir, testHarnessFileName), pc.after.pkgName) {
		for _, w := range pc.after.headlessWrappers {
			if pc.before != nil && pc.before.headlessWrapperSet[w.name] {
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
			if pc.before != nil && pc.before.largeFakeSet[f.name] {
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
