package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
)

const (
	maxAllowedNesting = 4
	minGuardAtoms     = 3
	maxAllowedGuards  = 2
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
	baseSHA      string
	scannedFiles int
	touchedFiles int
	funcRows     []funcRow
	guardRows    []guardRow
	failures     int
}

func analyzeCandidates(ctx context.Context, repoRoot, baseSHA string, candidates []fileCandidate) (*analysisReport, error) {
	rep := &analysisReport{
		baseSHA: baseSHA,
	}
	for _, c := range candidates {
		if err := analyzeCandidate(ctx, repoRoot, baseSHA, c, rep); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(rep.funcRows, func(a, b funcRow) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line), cmp.Compare(a.name, b.name))
	})
	slices.SortFunc(rep.guardRows, func(a, b guardRow) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.expr, b.expr))
	})
	return rep, nil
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
				return nil
			}
		}
	}

	rep.scannedFiles++
	beforeFuncs := len(rep.funcRows)
	beforeGuards := len(rep.guardRows)
	compareFuncs(c.afterPath, before, after, rep)
	compareGuards(c.afterPath, before, after, rep)
	if len(rep.funcRows) > beforeFuncs || len(rep.guardRows) > beforeGuards {
		rep.touchedFiles++
	}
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
		if cl.branches == 0 && cl.maxDepth <= maxAllowedNesting {
			continue
		}
		name := fmt.Sprintf("%s$func%d", hostKey, i+1)
		failed := cl.maxDepth > maxAllowedNesting
		verdict := "PASS"
		if failed {
			verdict = fmt.Sprintf("FAIL (closure depth >= %d)", maxAllowedNesting+1)
		}
		rep.addFuncRow(funcRow{
			file:          relPath,
			name:          name,
			line:          cl.line,
			status:        "ADDED",
			afterDepth:    cl.maxDepth,
			afterBranches: cl.branches,
			verdict:       verdict,
			failed:        failed,
		})
	}
}

func compareClosures(relPath, hostKey string, before, after []closureStat, rep *analysisReport) {
	matchedBefore := make([]bool, len(before))
	matchedAfter := make([]bool, len(after))

	// First pass: pair unchanged closure bodies by canonical text so shifting
	// line numbers or inserting sibling closures never causes false diffs.
	for i, a := range after {
		for j, b := range before {
			if !matchedBefore[j] && a.canonical == b.canonical {
				matchedAfter[i] = true
				matchedBefore[j] = true
				break
			}
		}
	}

	var remBefore []closureStat
	for j, b := range before {
		if !matchedBefore[j] {
			remBefore = append(remBefore, b)
		}
	}

	remIdx := 0
	for i, a := range after {
		if matchedAfter[i] {
			continue
		}
		name := fmt.Sprintf("%s$func%d", hostKey, i+1)
		if remIdx < len(remBefore) {
			b := remBefore[remIdx]
			remIdx++
			failed := a.maxDepth > maxAllowedNesting && a.maxDepth > b.maxDepth
			rep.addFuncRow(funcRow{
				file:           relPath,
				name:           name,
				line:           a.line,
				status:         "MODIFIED",
				beforeDepth:    b.maxDepth,
				afterDepth:     a.maxDepth,
				beforeBranches: b.branches,
				afterBranches:  a.branches,
				verdict:        modifiedVerdict(b.maxDepth, a.maxDepth, failed),
				failed:         failed,
			})
			continue
		}
		failed := a.maxDepth > maxAllowedNesting
		verdict := "PASS"
		if failed {
			verdict = fmt.Sprintf("FAIL (closure depth >= %d)", maxAllowedNesting+1)
		}
		rep.addFuncRow(funcRow{
			file:          relPath,
			name:          name,
			line:          a.line,
			status:        "ADDED",
			afterDepth:    a.maxDepth,
			afterBranches: a.branches,
			verdict:       verdict,
			failed:        failed,
		})
	}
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
	if rep.scannedFiles == 0 {
		_, _ = fmt.Fprintf(w, "structcheck: base %s, no modified production Go files\n", shortSHA)
		return
	}

	_, _ = fmt.Fprintf(w, "structcheck: base %s, scanned %d production file(s)\n\n", shortSHA, rep.scannedFiles)
	writeFuncTable(w, rep.funcRows)
	_, _ = fmt.Fprintln(w)
	writeGuardTable(w, rep.guardRows)
	_, _ = fmt.Fprintf(w, "\nstructcheck: summary: %d file(s) scanned, %d function(s) touched, %d guard group(s) flagged, %d failure(s)\n",
		rep.scannedFiles, len(rep.funcRows), len(rep.guardRows), rep.failures)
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
