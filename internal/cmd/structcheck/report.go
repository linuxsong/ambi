package main

import (
	"cmp"
	"context"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

const (
	maxAllowedNesting    = 4
	minGuardAtoms        = 3
	maxAllowedGuards     = 2
	minClosureSimilarity = 0.4
)

type funcRow struct {
	file           string
	name           string
	line           int
	status         string
	beforeDepth    int
	afterDepth     int
	beforeBranches int
	afterBranches  int
	verdict        string
	failed         bool
}

type guardRow struct {
	file        string
	expr        string
	beforeCount int
	afterCount  int
	sites       []guardSite
	verdict     string
	failed      bool
}

type analysisReport struct {
	baseSHA          string
	scannedFiles     int
	scannedTestFiles int
	deletedTestFiles int
	funcRows         []funcRow
	guardRows        []guardRow
	testIssues       []testIssue
	warnings         int
	failures         int
}

func (r *analysisReport) addTestIssue(issue testIssue) {
	if issue.severity == "FAIL" {
		r.failures++
	} else {
		r.warnings++
	}
	r.testIssues = append(r.testIssues, issue)
}

func analyzeCandidates(ctx context.Context, repoRoot, baseSHA string, candidates []fileCandidate) (*analysisReport, error) {
	rep := &analysisReport{
		baseSHA: baseSHA,
	}
	var testCandidates []fileCandidate
	for _, c := range candidates {
		if c.isTest {
			testCandidates = append(testCandidates, c)
			continue
		}
		if err := analyzeCandidate(ctx, repoRoot, baseSHA, c, rep); err != nil {
			return nil, err
		}
	}
	if err := analyzeTestCandidates(ctx, repoRoot, baseSHA, testCandidates, rep); err != nil {
		return nil, err
	}
	slices.SortFunc(rep.funcRows, func(a, b funcRow) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line), cmp.Compare(a.name, b.name))
	})
	slices.SortFunc(rep.guardRows, func(a, b guardRow) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.expr, b.expr))
	})
	slices.SortFunc(rep.testIssues, func(a, b testIssue) int {
		return cmp.Or(
			cmp.Compare(a.file, b.file),
			cmp.Compare(a.line, b.line),
			cmp.Compare(a.rule, b.rule),
			cmp.Compare(a.symbol, b.symbol),
		)
	})
	return rep, nil
}

func analyzeTestCandidates(ctx context.Context, repoRoot, baseSHA string, candidates []fileCandidate, rep *analysisReport) error {
	if len(candidates) == 0 {
		return nil
	}
	parsed := make([]parsedTestCandidate, 0, len(candidates))
	for _, c := range candidates {
		pc, ok, err := loadTestCandidate(ctx, repoRoot, baseSHA, c)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if c.deleted {
			rep.deletedTestFiles++
		} else {
			rep.scannedTestFiles++
		}
		parsed = append(parsed, pc)
	}
	comparePackageTestHygiene(repoRoot, parsed, rep)
	if err := checkDuplicateTopLevelTests(repoRoot, parsed, rep); err != nil {
		return err
	}
	return nil
}

func loadTestCandidate(ctx context.Context, repoRoot, baseSHA string, c fileCandidate) (parsedTestCandidate, bool, error) {
	var after *testFileSummary
	if !c.deleted {
		afterSrc, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(c.afterPath)))
		if err != nil {
			return parsedTestCandidate{}, false, fmt.Errorf("read %s: %w", c.afterPath, err)
		}
		after, err = parseTestFileSummary(c.afterPath, afterSrc)
		if err != nil {
			return parsedTestCandidate{}, false, err
		}
		if after.generated {
			return parsedTestCandidate{}, false, nil
		}
	}

	var before *testFileSummary
	if c.hasBefore {
		beforeSrc, ok, err := readFileAtCommit(ctx, repoRoot, baseSHA, c.beforePath)
		if err != nil {
			return parsedTestCandidate{}, false, err
		}
		if ok {
			before, err = parseTestFileSummary(c.beforePath, beforeSrc)
			if err != nil {
				return parsedTestCandidate{}, false, err
			}
			if before.generated {
				before = nil
			}
		}
	}
	if c.deleted && before == nil {
		return parsedTestCandidate{}, false, nil
	}
	return parsedTestCandidate{candidate: c, before: before, after: after}, true, nil
}

func analyzeCandidate(ctx context.Context, repoRoot, baseSHA string, c fileCandidate, rep *analysisReport) error {
	afterSrc, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(c.afterPath)))
	if err != nil {
		return fmt.Errorf("read %s: %w", c.afterPath, err)
	}
	after, err := parseAndAnalyzeFile(c.afterPath, afterSrc)
	if err != nil {
		return err
	}
	if after.generated {
		return nil
	}

	var before *fileAnalysis
	if c.hasBefore {
		beforeSrc, ok, err := readFileAtCommit(ctx, repoRoot, baseSHA, c.beforePath)
		if err != nil {
			return err
		}
		if ok {
			before, err = parseAndAnalyzeFile(c.beforePath, beforeSrc)
			if err != nil {
				return err
			}
			if before.generated {
				// Treat files converted from generated to hand-written as new production code.
				before = nil
			}
		}
	}

	rep.scannedFiles++
	compareFuncs(c.afterPath, before, after, rep)
	compareGuards(c.afterPath, before, after, rep)
	return nil
}

func compareFuncs(relPath string, before, after *fileAnalysis, rep *analysisReport) {
	for _, fn := range after.funcs {
		beforeFn, exists := lookupBeforeFunc(before, fn.key)
		isVarHolder := strings.HasPrefix(fn.key, "var:")
		if !exists {
			if !isVarHolder {
				rep.addFuncRow(buildAddedFuncRow(relPath, fn))
			}
			compareAddedClosures(relPath, fn.key, fn.closures, rep)
			continue
		}
		if fn.canonical == beforeFn.canonical {
			continue
		}
		if !isVarHolder {
			rep.addFuncRow(buildModifiedFuncRow(relPath, beforeFn, fn))
		}
		compareClosures(relPath, fn.key, beforeFn.closures, fn.closures, rep)
	}
}

func lookupBeforeFunc(before *fileAnalysis, key string) (funcStat, bool) {
	if before == nil {
		return funcStat{}, false
	}
	idx, ok := before.funcByKey[key]
	if !ok {
		return funcStat{}, false
	}
	return before.funcs[idx], true
}

func (r *analysisReport) addFuncRow(row funcRow) {
	if row.failed {
		r.failures++
	}
	r.funcRows = append(r.funcRows, row)
}

func shouldSkipTrivialClosure(cl closureStat) bool {
	return cl.branches == 0 && cl.maxDepth <= maxAllowedNesting
}

func buildAddedFuncRow(relPath string, fn funcStat) funcRow {
	failed := fn.maxDepth > maxAllowedNesting
	verdict := "PASS"
	if failed {
		verdict = fmt.Sprintf("FAIL (depth >= %d)", maxAllowedNesting+1)
	}
	return funcRow{
		file:          relPath,
		name:          fn.key,
		line:          fn.line,
		status:        "ADDED",
		afterDepth:    fn.maxDepth,
		afterBranches: fn.branches,
		verdict:       verdict,
		failed:        failed,
	}
}

func buildModifiedFuncRow(relPath string, before, after funcStat) funcRow {
	failed := after.maxDepth > maxAllowedNesting && after.maxDepth > before.maxDepth
	verdict := modifiedVerdict(before.maxDepth, after.maxDepth, failed)
	return funcRow{
		file:           relPath,
		name:           after.key,
		line:           after.line,
		status:         "MODIFIED",
		beforeDepth:    before.maxDepth,
		afterDepth:     after.maxDepth,
		beforeBranches: before.branches,
		afterBranches:  after.branches,
		verdict:        verdict,
		failed:         failed,
	}
}

func buildAddedClosureRow(relPath, name string, cl closureStat) funcRow {
	failed := cl.maxDepth > maxAllowedNesting
	verdict := "PASS"
	if failed {
		verdict = fmt.Sprintf("FAIL (closure depth >= %d)", maxAllowedNesting+1)
	}
	return funcRow{
		file:          relPath,
		name:          name,
		line:          cl.line,
		status:        "ADDED",
		afterDepth:    cl.maxDepth,
		afterBranches: cl.branches,
		verdict:       verdict,
		failed:        failed,
	}
}

func buildModifiedClosureRow(relPath, name string, before, after closureStat) funcRow {
	failed := after.maxDepth > maxAllowedNesting && after.maxDepth > before.maxDepth
	return funcRow{
		file:           relPath,
		name:           name,
		line:           after.line,
		status:         "MODIFIED",
		beforeDepth:    before.maxDepth,
		afterDepth:     after.maxDepth,
		beforeBranches: before.branches,
		afterBranches:  after.branches,
		verdict:        modifiedVerdict(before.maxDepth, after.maxDepth, failed),
		failed:         failed,
	}
}

func modifiedVerdict(beforeDepth, afterDepth int, failed bool) string {
	switch {
	case failed:
		return fmt.Sprintf("FAIL (depth increased >= %d)", maxAllowedNesting+1)
	case afterDepth > maxAllowedNesting && afterDepth < beforeDepth:
		return "PASS (ratchet: improved)"
	case afterDepth > maxAllowedNesting && afterDepth == beforeDepth:
		return "PASS (ratchet: unchanged)"
	case afterDepth < beforeDepth:
		return "PASS (improved)"
	default:
		return "PASS"
	}
}

func compareAddedClosures(relPath, hostKey string, closures []closureStat, rep *analysisReport) {
	for i, cl := range closures {
		if shouldSkipTrivialClosure(cl) {
			continue
		}
		name := fmt.Sprintf("%s$func%d", hostKey, i+1)
		rep.addFuncRow(buildAddedClosureRow(relPath, name, cl))
	}
}

func compareClosures(relPath, hostKey string, before, after []closureStat, rep *analysisReport) {
	matchedBefore := make([]bool, len(before))
	matchedAfter := make([]bool, len(after))

	// Pass 1: exact canonical matches keep line shifts and sibling insertions silent.
	for i, a := range after {
		for j, b := range before {
			if !matchedBefore[j] && a.canonical == b.canonical {
				matchedAfter[i] = true
				matchedBefore[j] = true
				break
			}
		}
	}

	pairOf := pairRemainingClosures(before, after, matchedBefore, matchedAfter)
	for i, a := range after {
		if matchedAfter[i] {
			continue
		}
		name := fmt.Sprintf("%s$func%d", hostKey, i+1)
		if j := pairOf[i]; j >= 0 {
			rep.addFuncRow(buildModifiedClosureRow(relPath, name, before[j], a))
			continue
		}
		if shouldSkipTrivialClosure(a) {
			continue
		}
		rep.addFuncRow(buildAddedClosureRow(relPath, name, a))
	}
}

type closureCandidatePair struct {
	afterIdx  int
	beforeIdx int
	score     float64
	lineDiff  int
}

type tokenBag struct {
	counts map[string]int
	total  int
}

func pairRemainingClosures(before, after []closureStat, matchedBefore, matchedAfter []bool) []int {
	pairOf := make([]int, len(after))
	for i := range pairOf {
		pairOf[i] = -1
	}

	usedBefore := slices.Clone(matchedBefore)
	usedAfter := slices.Clone(matchedAfter)
	greedyMatchSimilarClosures(before, after, usedBefore, usedAfter, pairOf)
	return pairOf
}

func greedyMatchSimilarClosures(before, after []closureStat, usedBefore, usedAfter []bool, pairOf []int) {
	beforeBags := make([]tokenBag, len(before))
	for j, b := range before {
		if !usedBefore[j] {
			beforeBags[j] = tokenizeCanonical(b.canonical)
		}
	}
	afterBags := make([]tokenBag, len(after))
	for i, a := range after {
		if !usedAfter[i] {
			afterBags[i] = tokenizeCanonical(a.canonical)
		}
	}

	var pairs []closureCandidatePair
	for i, a := range after {
		if usedAfter[i] {
			continue
		}
		pairs = appendClosureCandidatePairs(pairs, i, a, before, usedBefore, afterBags[i], beforeBags)
	}

	slices.SortFunc(pairs, func(a, b closureCandidatePair) int {
		return cmp.Or(
			cmp.Compare(b.score, a.score),
			cmp.Compare(a.lineDiff, b.lineDiff),
			cmp.Compare(a.afterIdx, b.afterIdx),
			cmp.Compare(a.beforeIdx, b.beforeIdx),
		)
	})
	for _, p := range pairs {
		if usedAfter[p.afterIdx] || usedBefore[p.beforeIdx] {
			continue
		}
		pairOf[p.afterIdx] = p.beforeIdx
		usedAfter[p.afterIdx] = true
		usedBefore[p.beforeIdx] = true
	}
}

func appendClosureCandidatePairs(
	pairs []closureCandidatePair,
	afterIdx int,
	a closureStat,
	before []closureStat,
	usedBefore []bool,
	afterBag tokenBag,
	beforeBags []tokenBag,
) []closureCandidatePair {
	for j, b := range before {
		if usedBefore[j] {
			continue
		}
		score := tokenDiceSimilarity(afterBag, beforeBags[j])
		if score < minClosureSimilarity {
			continue
		}
		pairs = append(pairs, closureCandidatePair{
			afterIdx:  afterIdx,
			beforeIdx: j,
			score:     score,
			lineDiff:  absInt(a.line - b.line),
		})
	}
	return pairs
}

func tokenizeCanonical(src string) tokenBag {
	bag := tokenBag{counts: make(map[string]int)}
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(file, []byte(src), nil, 0)
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.COMMENT || (tok == token.SEMICOLON && lit == "\n") {
			continue
		}
		key := tok.String()
		if lit != "" {
			key += ":" + lit
		}
		bag.counts[key]++
		bag.total++
	}
	return bag
}

func tokenDiceSimilarity(a, b tokenBag) float64 {
	if a.total == 0 || b.total == 0 {
		return 0
	}
	common := 0
	for tok, ca := range a.counts {
		if cb := b.counts[tok]; cb > 0 {
			common += min(ca, cb)
		}
	}
	return 2.0 * float64(common) / float64(a.total+b.total)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func compareGuards(relPath string, before, after *fileAnalysis, rep *analysisReport) {
	for expr, g := range after.guards {
		afterCount := len(g.sites)
		beforeCount := 0
		if before != nil {
			if bg, ok := before.guards[expr]; ok {
				beforeCount = len(bg.sites)
			}
		}
		row, include := evaluateGuardRow(relPath, g, beforeCount, afterCount)
		if !include {
			continue
		}
		if row.failed {
			rep.failures++
		}
		rep.guardRows = append(rep.guardRows, row)
	}
}

func evaluateGuardRow(relPath string, g guardGroup, beforeCount, afterCount int) (guardRow, bool) {
	if afterCount <= 1 {
		return guardRow{}, false
	}
	row := guardRow{
		file:        relPath,
		expr:        g.expr,
		beforeCount: beforeCount,
		afterCount:  afterCount,
		sites:       g.sites,
	}
	if afterCount > maxAllowedGuards && afterCount > beforeCount {
		row.failed = true
		row.verdict = fmt.Sprintf("FAIL (>= %d occurrences, increased)", maxAllowedGuards+1)
		return row, true
	}
	if afterCount > maxAllowedGuards {
		row.verdict = "PASS (ratchet: pre-existing/improved)"
		return row, true
	}
	if afterCount == maxAllowedGuards && afterCount > beforeCount {
		row.verdict = "NOTE (2 occurrences)"
		return row, true
	}
	return guardRow{}, false
}

func writeReport(w io.Writer, rep *analysisReport) {
	shortSHA := rep.baseSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	if rep.scannedFiles == 0 && rep.scannedTestFiles == 0 && rep.deletedTestFiles == 0 {
		_, _ = fmt.Fprintf(w, "structcheck: base %s, no modified production Go files\n", shortSHA)
		return
	}

	if rep.deletedTestFiles > 0 {
		_, _ = fmt.Fprintf(w, "structcheck: base %s, scanned %d production file(s), %d test file(s), %d deleted test file(s)\n\n",
			shortSHA, rep.scannedFiles, rep.scannedTestFiles, rep.deletedTestFiles)
	} else {
		_, _ = fmt.Fprintf(w, "structcheck: base %s, scanned %d production file(s), %d test file(s)\n\n",
			shortSHA, rep.scannedFiles, rep.scannedTestFiles)
	}
	if rep.scannedFiles > 0 {
		writeFuncTable(w, rep.funcRows)
		_, _ = fmt.Fprintln(w)
		writeGuardTable(w, rep.guardRows)
	}
	if len(rep.testIssues) > 0 {
		if rep.scannedFiles > 0 {
			_, _ = fmt.Fprintln(w)
		}
		writeTestHygieneTable(w, rep.testIssues)
	}
	_, _ = fmt.Fprintf(w, "\nstructcheck: summary: %d production + %d test file(s) scanned (%d deleted test), %d function(s) touched, %d guard group(s) flagged, %d test issue(s), %d warning(s), %d failure(s)\n",
		rep.scannedFiles, rep.scannedTestFiles, rep.deletedTestFiles, len(rep.funcRows), len(rep.guardRows), len(rep.testIssues), rep.warnings, rep.failures)
}

func writeTestHygieneTable(w io.Writer, issues []testIssue) {
	_, _ = fmt.Fprintln(w, "=== Test Hygiene ===")
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "FILE\tRULE\tSYMBOL\tVERDICT")
	for _, it := range issues {
		_, _ = fmt.Fprintf(tw, "%s:%d\t%s\t%s\t%s\n", it.file, it.line, it.rule, it.symbol, it.detail)
	}
	_ = tw.Flush()
}

func writeFuncTable(w io.Writer, rows []funcRow) {
	_, _ = fmt.Fprintln(w, "=== Function Nesting & Branch Perspective ===")
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(w, "(none)")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "FILE\tFUNCTION\tSTATUS\tNEST (before->after)\tBRANCHES (before->after)\tVERDICT")
	for _, r := range rows {
		nestCol := formatDeltaMetric(r.status == "ADDED", r.beforeDepth, r.afterDepth)
		branchCol := formatDeltaMetric(r.status == "ADDED", r.beforeBranches, r.afterBranches)
		_, _ = fmt.Fprintf(tw, "%s:%d\t%s\t%s\t%s\t%s\t%s\n",
			r.file, r.line, r.name, r.status, nestCol, branchCol, r.verdict)
	}
	_ = tw.Flush()
}

func formatDeltaMetric(added bool, beforeVal, afterVal int) string {
	if added {
		return fmt.Sprintf("0 -> %d", afterVal)
	}
	delta := afterVal - beforeVal
	switch {
	case delta > 0:
		return fmt.Sprintf("%d -> %d (+%d)", beforeVal, afterVal, delta)
	case delta < 0:
		return fmt.Sprintf("%d -> %d (%d)", beforeVal, afterVal, delta)
	default:
		return fmt.Sprintf("%d -> %d (0)", beforeVal, afterVal)
	}
}

func writeGuardTable(w io.Writer, rows []guardRow) {
	_, _ = fmt.Fprintf(w, "=== Repeated Compound Guards (>= %d atoms) ===\n", minGuardAtoms)
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(w, "(none)")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "FILE\tCOUNT (before->after)\tVERDICT\tEXPRESSION")
	for _, r := range rows {
		countCol := formatDeltaMetric(r.beforeCount == 0, r.beforeCount, r.afterCount)
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.file, countCol, r.verdict, r.expr)
	}
	_ = tw.Flush()
	for _, r := range rows {
		_, _ = fmt.Fprintf(w, "  sites (%s): %s\n", r.expr, formatGuardSites(r.sites))
	}
}
