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

type pkgSymKey struct {
	dir          string
	includeTests bool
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
	workSyms := map[pkgSymKey]map[string]bool{}
	baseSyms := map[pkgSymKey]map[string]bool{}
	symsFor := func(cache map[pkgSymKey]map[string]bool, f string, readFile func(string) ([]byte, error), listDir func(string) ([]string, error)) map[string]bool {
		if listDir == nil {
			return nil
		}
		key := pkgSymKey{dir: path.Dir(filepath.ToSlash(f)), includeTests: strings.HasSuffix(f, "_test.go")}
		if cached, ok := cache[key]; ok {
			return cached
		}
		syms := collectPackageSyncSymbols(key.dir, key.includeTests, listDir, readFile)
		cache[key] = syms
		return syms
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
		if data, err := readWorkFile(f); err == nil && fileUsesConcurrency(f, data, pattern, symsFor(workSyms, f, readWorkFile, listWorkDir)) {
			return true, fmt.Sprintf("%s uses concurrency", f)
		}
		if data, err := readBaseFile(f); err == nil && fileUsesConcurrency(f, data, pattern, symsFor(baseSyms, f, readBaseFile, listBaseDir)) {
			return true, fmt.Sprintf("%s used concurrency", f)
		}
	}
	return false, ""
}

func fileUsesConcurrency(filePath string, src []byte, pattern *regexp.Regexp, pkgSyncSymbols map[string]bool) bool {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filePath, src, 0)
	if err != nil {
		re := pattern
		if re == nil {
			re = defaultRaceRegex
		}
		return matchLines(re, src)
	}
	astHit := hasConcurrencyAST(filePath, file, pkgSyncSymbols)
	if pattern == nil || pattern.String() == DefaultRacePattern {
		return astHit
	}
	return astHit || matchLines(pattern, src)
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
		var alias string
		switch {
		case imp.Name != nil:
			alias = imp.Name.Name
		default:
			alias = path.Base(impPath)
		}
		if alias == "_" || alias == "." {
			continue
		}
		switch impPath {
		case "sync":
			syncAliases[alias] = true
		case "sync/atomic":
			atomicAliases[alias] = true
		case "time":
			timeAliases[alias] = true
		case "runtime":
			runtimeAliases[alias] = true
		}
	}
	return syncAliases, atomicAliases, timeAliases, runtimeAliases
}

func hasConcurrencyAST(filePath string, file *ast.File, pkgSyncSymbols map[string]bool) bool {
	for _, imp := range file.Imports {
		if impPath, err := strconv.Unquote(imp.Path.Value); err == nil && (impPath == "sync" || impPath == "sync/atomic") {
			return true
		}
	}
	_, _, timeAliases, runtimeAliases := collectConcurrencyAliases(file)
	isTest := strings.HasSuffix(filePath, "_test.go")
	hit := false
	ast.Inspect(file, func(n ast.Node) bool {
		if hit || n == nil {
			return false
		}
		switch x := n.(type) {
		case *ast.GoStmt, *ast.ChanType, *ast.SendStmt, *ast.SelectStmt:
			hit = true
			return false
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				hit = true
				return false
			}
		case *ast.CallExpr:
			if callUsesConcurrency(x, isTest, timeAliases, runtimeAliases, pkgSyncSymbols) {
				hit = true
				return false
			}
		}
		return true
	})
	return hit
}

func callUsesConcurrency(call *ast.CallExpr, isTest bool, timeAliases, runtimeAliases, pkgSyncSymbols map[string]bool) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	name := sel.Sel.Name
	if ident, ok := sel.X.(*ast.Ident); ok {
		if timeAliases[ident.Name] && name == "AfterFunc" {
			return true
		}
		if runtimeAliases[ident.Name] && (name == "LockOSThread" || name == "UnlockOSThread") {
			return true
		}
	}
	if isTest && ((name == "Parallel" && len(call.Args) == 0) || (name == "RunParallel" && len(call.Args) == 1)) {
		return true
	}
	if lockMethodNames[name] && len(call.Args) == 0 {
		return true
	}
	if strings.HasPrefix(name, "CompareAndSwap") {
		return true
	}
	if !syncMethodNames[name] || len(pkgSyncSymbols) == 0 {
		return false
	}
	switch recv := stripReceiverExpr(sel.X).(type) {
	case *ast.SelectorExpr:
		return pkgSyncSymbols[recv.Sel.Name]
	case *ast.Ident:
		return pkgSyncSymbols[recv.Name]
	}
	return false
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
		default:
			return expr
		}
	}
	return nil
}

func collectPackageSyncSymbols(dir string, includeTests bool, listDir func(string) ([]string, error), readFile func(string) ([]byte, error)) map[string]bool {
	files, err := listDir(dir)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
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
		if err != nil {
			continue
		}
		collectFileSyncSymbols(parsed, out)
	}
	return out
}

func collectFileSyncSymbols(file *ast.File, out map[string]bool) {
	syncAliases, atomicAliases, _, _ := collectConcurrencyAliases(file)
	if len(syncAliases) == 0 && len(atomicAliases) == 0 {
		return
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		switch gen.Tok {
		case token.TYPE:
			collectStructFieldsInDecl(gen, syncAliases, atomicAliases, out)
		case token.VAR:
			collectVarSyncSymbols(gen, syncAliases, atomicAliases, out)
		default:
		}
	}
}

func collectStructFieldsInDecl(gen *ast.GenDecl, syncAliases, atomicAliases, out map[string]bool) {
	ast.Inspect(gen, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		collectStructSyncFields(st, syncAliases, atomicAliases, out)
		return true
	})
}

func collectStructSyncFields(st *ast.StructType, syncAliases, atomicAliases, out map[string]bool) {
	for _, field := range st.Fields.List {
		if !isSyncOrAtomicTypeExpr(field.Type, syncAliases, atomicAliases) {
			continue
		}
		if len(field.Names) > 0 {
			for _, name := range field.Names {
				if name.Name != "_" {
					out[name.Name] = true
				}
			}
			continue
		}
		if base := embeddedTypeBaseName(field.Type); base != "" {
			out[base] = true
		}
	}
}

func collectVarSyncSymbols(gen *ast.GenDecl, syncAliases, atomicAliases, out map[string]bool) {
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		if vs.Type != nil {
			if st, ok := vs.Type.(*ast.StructType); ok && st.Fields != nil {
				collectStructSyncFields(st, syncAliases, atomicAliases, out)
			}
			if !isSyncOrAtomicTypeExpr(vs.Type, syncAliases, atomicAliases) {
				continue
			}
			for _, name := range vs.Names {
				if name.Name != "_" {
					out[name.Name] = true
				}
			}
			continue
		}
		for i, name := range vs.Names {
			if name.Name == "_" || i >= len(vs.Values) {
				continue
			}
			if isSyncOrAtomicInitExpr(vs.Values[i], syncAliases, atomicAliases) {
				out[name.Name] = true
			}
		}
	}
}

func isSyncOrAtomicTypeExpr(expr ast.Expr, syncAliases, atomicAliases map[string]bool) bool {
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
		case *ast.SelectorExpr:
			ident, ok := e.X.(*ast.Ident)
			return ok && (syncAliases[ident.Name] || atomicAliases[ident.Name])
		default:
			return false
		}
	}
	return false
}

func isSyncOrAtomicInitExpr(expr ast.Expr, syncAliases, atomicAliases map[string]bool) bool {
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
			return isSyncOrAtomicTypeExpr(e.Type, syncAliases, atomicAliases)
		case *ast.CallExpr:
			if ident, ok := e.Fun.(*ast.Ident); ok && ident.Name == "new" && len(e.Args) == 1 {
				return isSyncOrAtomicTypeExpr(e.Args[0], syncAliases, atomicAliases)
			}
			if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
				ident, ok := sel.X.(*ast.Ident)
				return ok && syncAliases[ident.Name] && sel.Sel.Name == "NewCond"
			}
			return false
		default:
			return false
		}
	}
	return false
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
