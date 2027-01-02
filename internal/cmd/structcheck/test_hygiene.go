package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	testHarnessFileName = "test_harness_test.go"
	testFakesFileName   = "test_fakes_test.go"
	minLargeFakeMethods = 6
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

var (
	reTokRound      = regexp.MustCompile(`^r[0-9]+$`)
	reTokRoundWord  = regexp.MustCompile(`^round[0-9]+$`)
	reTokDecision   = regexp.MustCompile(`^d[0-9]{4}$`)
	reTokADR        = regexp.MustCompile(`^adr[0-9]+$`)
	reTokStage      = regexp.MustCompile(`^stage[0-9]+[a-z0-9]*$`)
	reTokPhaseNum   = regexp.MustCompile(`^phase[0-9]+[a-z0-9]*$`)
	reTokRouteWave  = regexp.MustCompile(`^(?:route|wave)[0-9]+$`)
	reTokNumSuffix  = regexp.MustCompile(`^[0-9]+[a-z0-9]*$`)
	reTokMilestoneM = regexp.MustCompile(`^m[0-9]+$`)
	reTokPriority   = regexp.MustCompile(`^p[0-2]$`)

	reSubReviewTicket = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:[A-Za-z]_)?[Pp][0-2]_[0-9]+`)
	reSubPatchSmell   = regexp.MustCompile(`(?i)patch[_-]?smell`)
	reSubRoundPrefix  = regexp.MustCompile(`^[Rr][0-9]+[_-](?:[Pp][0-2]|[A-Za-z])`)
	reSubRoundTag     = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[Rr][0-9]+[_-]?(?:[Rr]egress|[Cc]losure|[Ff]inal|[Pp][0-2])`)
	reSubDecisionID   = regexp.MustCompile(`(?:^|[^A-Za-z0-9])[Dd][0-9]{4}(?:[^0-9]|$)`)
	reSubADRID        = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:ADR|adr)[_-]?[0-9]+(?:[^0-9]|$)`)
	reSubStageID      = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:Stage|stage)[0-9]+[A-Za-z0-9]*`)
	reSubRoundWord    = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:Round|round)[0-9]+(?:[^0-9]|$)`)
	reSubMilestone    = regexp.MustCompile(`(?:^|[^A-Za-z0-9])M[0-9]+[a-z][0-9]*[A-Za-z0-9]*(?:[_-]|$)`)
)

var graphicsR8Context = map[string]bool{
	"mask": true, "masks": true, "tex": true, "texture": true, "textures": true,
	"format": true, "surface": true, "glyph": true, "glyphs": true, "atlas": true,
	"channel": true, "buffer": true, "alpha": true, "unorm": true, "pixel": true,
	"pixels": true, "image": true, "a8": true,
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

// matchProcessTestFilename reports whether a *_test.go path uses process-oriented
// naming (review rounds, decision/ADR numbers, delivery stages, milestones, or
// generic closure/regression buckets) instead of a behavior domain name.
func matchProcessTestFilename(relPath string) (string, bool) {
	base := path.Base(relPath)
	if !strings.HasSuffix(base, "_test.go") {
		return "", false
	}
	stem := strings.ToLower(strings.TrimSuffix(base, "_test.go"))
	if stem == "smoke" || strings.HasSuffix(stem, "_smoke") {
		return "", false
	}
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

func matchFilenameToken(tokens []string, idx int, tok string) (string, bool) {
	switch {
	case reTokRound.MatchString(tok):
		if tok == "r8" && hasGraphicsR8Context(tokens) {
			return "", false
		}
		return fmt.Sprintf("process round token %q", tok), true
	case reTokRoundWord.MatchString(tok):
		return fmt.Sprintf("process round token %q", tok), true
	case reTokDecision.MatchString(tok):
		return fmt.Sprintf("decision ID token %q (put D-number in comments)", tok), true
	case reTokADR.MatchString(tok):
		return fmt.Sprintf("ADR ID token %q (put ADR-number in comments)", tok), true
	case reTokStage.MatchString(tok):
		return fmt.Sprintf("delivery stage token %q", tok), true
	case reTokPhaseNum.MatchString(tok):
		return fmt.Sprintf("numbered phase token %q", tok), true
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
		if reason, hit := matchTestFuncToken(tokens, i, tok); hit {
			return reason, true
		}
	}
	return "", false
}

func matchTestFuncToken(tokens []string, idx int, tok string) (string, bool) {
	switch {
	case reTokDecision.MatchString(tok):
		return fmt.Sprintf("decision ID %q (put D-number in comments)", tokens[idx]), true
	case reTokADR.MatchString(tok):
		return fmt.Sprintf("ADR ID %q (put ADR-number in comments)", tokens[idx]), true
	case reTokRound.MatchString(tok):
		if tok == "r8" && hasGraphicsR8Context(tokens) {
			return "", false
		}
		return fmt.Sprintf("review round tag %q", tokens[idx]), true
	case reTokRoundWord.MatchString(tok):
		return fmt.Sprintf("review round tag %q", tokens[idx]), true
	case reTokPriority.MatchString(tok):
		return fmt.Sprintf("review severity tag %q", tokens[idx]), true
	case reTokStage.MatchString(tok):
		return fmt.Sprintf("delivery stage tag %q", tokens[idx]), true
	case reTokRouteWave.MatchString(tok):
		return fmt.Sprintf("process route/wave tag %q", tokens[idx]), true
	case tok == "regressions":
		return fmt.Sprintf("generic bucket %q", tokens[idx]), true
	case tok == "closure" && idx > 0 && strings.EqualFold(tokens[idx-1], "final"):
		return "process tag \"FinalClosure\"", true
	case tok == "smell" && idx > 0 && strings.EqualFold(tokens[idx-1], "patch"):
		return "review tag \"PatchSmell\"", true
	default:
		return "", false
	}
}

var geometrySubtestWords = map[string]bool{
	"radius": true, "radii": true, "rect": true, "row": true, "rows": true,
	"to": true, "vs": true, "x": true, "y": true,
}

func isGeometryRoundPrefix(name string) bool {
	sep := strings.IndexAny(name, "_-")
	if sep <= 0 || sep+1 >= len(name) {
		return false
	}
	prefix := strings.ToLower(name[:sep])
	rest := strings.ToLower(name[sep+1:])
	if prefix == "r8" && hasGraphicsR8Context(strings.FieldsFunc(rest, func(r rune) bool {
		return r == '_' || r == '-' || r == '/'
	})) {
		return true
	}
	nextWord := rest
	if i := strings.IndexAny(rest, "_-/"); i >= 0 {
		nextWord = rest[:i]
	}
	return geometrySubtestWords[nextWord]
}

// matchProcessSubtestName reports whether a literal t.Run("...") subtest name
// carries review tickets, round prefixes, decision/ADR numbers, or stage tags.
func matchProcessSubtestName(name string) (string, bool) {
	switch {
	case reSubReviewTicket.MatchString(name):
		return "review ticket tag (P0/P1/P2)", true
	case reSubPatchSmell.MatchString(name):
		return "review tag \"patch_smell\"", true
	case reSubRoundPrefix.MatchString(name) && !isGeometryRoundPrefix(name):
		return "review round prefix (rN_/RN_)", true
	case reSubRoundTag.MatchString(name):
		return "review round tag (rN/RN)", true
	case reSubDecisionID.MatchString(name):
		return "decision ID (Dxxxx; put in comments)", true
	case reSubADRID.MatchString(name):
		return "ADR ID (put in comments)", true
	case reSubStageID.MatchString(name):
		return "delivery stage tag (stageN)", true
	case reSubRoundWord.MatchString(name):
		return "review round tag (roundN)", true
	case reSubMilestone.MatchString(name):
		return "milestone tag (M1x...)", true
	default:
		return "", false
	}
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
		testFuncSet:        make(map[string]bool),
		subtestCounts:      make(map[subtestKey]int),
		headlessWrapperSet: make(map[string]bool),
		largeFakeSet:       make(map[string]bool),
	}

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
			collectSubtestLiterals(fset, name, fn.Body, s)
			continue
		}
		if isHeadlessHelperWrapper(fn) {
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

func isGoTestFunc(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil {
		return false
	}
	return strings.HasPrefix(fn.Name.Name, "Test")
}

func collectSubtestLiterals(fset *token.FileSet, enclosing string, body *ast.BlockStmt, s *testFileSummary) {
	if body == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Run" {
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

func isHeadlessHelperWrapper(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Body == nil {
		return false
	}
	name := fn.Name.Name
	if strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Benchmark") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example") {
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
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			if fun.Name == "newHeadlessCore" {
				callsHeadless = true
			}
		case *ast.SelectorExpr:
			if fun.Sel.Name == "NewHeadless" {
				callsHeadless = true
			}
		}
		return !callsHeadless
	})
	return callsHeadless
}

func hasTestingParam(ft *ast.FuncType) bool {
	if ft == nil || ft.Params == nil {
		return false
	}
	for _, field := range ft.Params.List {
		if isTestingType(field.Type) {
			return true
		}
	}
	return false
}

func isTestingType(expr ast.Expr) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "testing" {
		return false
	}
	return sel.Sel.Name == "T" || sel.Sel.Name == "TB" || sel.Sel.Name == "B"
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

func compareTestHygiene(repoRoot string, c fileCandidate, before, after *testFileSummary, rep *analysisReport) {
	if c.newPath {
		if reason, hit := matchProcessTestFilename(c.afterPath); hit {
			rep.addTestIssue(testIssue{
				file:     c.afterPath,
				line:     1,
				symbol:   path.Base(c.afterPath),
				rule:     "T1-filename",
				detail:   fmt.Sprintf("FAIL (%s; name test file by behavior domain)", reason),
				severity: "FAIL",
			})
		}
	}

	compareAddedTestFuncs(c.afterPath, before, after, rep)
	compareAddedSubtests(c.afterPath, before, after, rep)
	compareSharedTestBaseHints(repoRoot, c.afterPath, before, after, rep)
}

func compareAddedTestFuncs(relPath string, before, after *testFileSummary, rep *analysisReport) {
	for _, fn := range after.testFuncs {
		if before != nil && before.testFuncSet[fn.name] {
			continue
		}
		if reason, hit := matchProcessTestFuncName(fn.name); hit {
			rep.addTestIssue(testIssue{
				file:     relPath,
				line:     fn.line,
				symbol:   fn.name,
				rule:     "T2-func",
				detail:   fmt.Sprintf("FAIL (%s; describe behavior invariant)", reason),
				severity: "FAIL",
			})
		}
	}
}

func compareAddedSubtests(relPath string, before, after *testFileSummary, rep *analysisReport) {
	var remainingBefore map[subtestKey]int
	if before != nil {
		remainingBefore = maps.Clone(before.subtestCounts)
	}
	for _, sub := range after.subtests {
		key := subtestKey{enclosing: sub.enclosing, name: sub.name}
		if remainingBefore[key] > 0 {
			remainingBefore[key]--
			continue
		}
		if reason, hit := matchProcessSubtestName(sub.name); hit {
			rep.addTestIssue(testIssue{
				file:     relPath,
				line:     sub.line,
				symbol:   sub.enclosing + "/" + sub.name,
				rule:     "T2-subtest",
				detail:   fmt.Sprintf("FAIL (%s; describe behavior case)", reason),
				severity: "FAIL",
			})
		}
	}
}

func compareSharedTestBaseHints(repoRoot, relPath string, before, after *testFileSummary, rep *analysisReport) {
	base := path.Base(relPath)
	pkgDir := filepath.Join(repoRoot, filepath.Dir(filepath.FromSlash(relPath)))

	if base != testHarnessFileName && fileExists(filepath.Join(pkgDir, testHarnessFileName)) {
		for _, w := range after.headlessWrappers {
			if before != nil && before.headlessWrapperSet[w.name] {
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

	if base != testFakesFileName && fileExists(filepath.Join(pkgDir, testFakesFileName)) {
		for _, f := range after.largeFakes {
			if before != nil && before.largeFakeSet[f.name] {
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

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
