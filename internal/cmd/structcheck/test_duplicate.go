package main

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxConstraintExtraTags = 10

type dupTestSite struct {
	file       string
	line       int
	name       string
	pkgName    string
	constraint constraint.Expr
}

var knownGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true,
	"freebsd": true, "hurd": true, "illumos": true, "ios": true,
	"js": true, "linux": true, "netbsd": true, "openbsd": true,
	"plan9": true, "solaris": true, "wasip1": true, "windows": true,
	"zos": true,
}

var unixGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true,
	"freebsd": true, "hurd": true, "illumos": true, "ios": true,
	"linux": true, "netbsd": true, "openbsd": true, "solaris": true,
}

var knownGOARCH = map[string]bool{
	"386": true, "amd64": true, "arm": true, "arm64": true,
	"loong64": true, "mips": true, "mips64": true, "mips64le": true,
	"mipsle": true, "ppc64": true, "ppc64le": true, "riscv64": true,
	"s390x": true, "wasm": true,
}

var baseTargetGOOS = []string{
	"darwin", "linux", "windows", "js", "wasip1", "android", "ios", "freebsd",
}

var baseTargetGOARCH = []string{
	"amd64", "arm64", "wasm",
}

func checkDuplicateTopLevelTests(repoRoot string, parsed []parsedTestCandidate, rep *analysisReport) error {
	touchedFiles := make(map[string]bool)
	touchedDirSet := make(map[string]bool)
	for _, pc := range parsed {
		if pc.candidate.deleted || pc.after == nil {
			continue
		}
		rel := pc.candidate.afterPath
		touchedFiles[rel] = true
		touchedDirSet[path.Dir(rel)] = true
	}
	if len(touchedDirSet) == 0 {
		return nil
	}

	dirs := make([]string, 0, len(touchedDirSet))
	for dir := range touchedDirSet {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)

	for _, dir := range dirs {
		byName, err := scanDirTopLevelTests(repoRoot, dir)
		if err != nil {
			return err
		}
		reportDuplicateDirTests(byName, touchedFiles, rep)
	}
	return nil
}

func scanDirTopLevelTests(repoRoot, dir string) (map[string][]dupTestSite, error) {
	absDir := filepath.Join(repoRoot, filepath.FromSlash(dir))
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", dir, err)
	}
	byName := make(map[string][]dupTestSite)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !isTestGoPath(name) || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		relPath := path.Join(dir, name)
		src, err := os.ReadFile(filepath.Join(absDir, name))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", relPath, err)
		}
		sites, err := parseDupTestFile(relPath, src)
		if err != nil {
			return nil, err
		}
		for _, site := range sites {
			byName[site.name] = append(byName[site.name], site)
		}
	}
	return byName, nil
}

func reportDuplicateDirTests(byName map[string][]dupTestSite, touchedFiles map[string]bool, rep *analysisReport) {
	names := make([]string, 0, len(byName))
	for name, sites := range byName {
		if len(sites) >= 2 {
			names = append(names, name)
		}
	}
	slices.Sort(names)

	for _, name := range names {
		sites := byName[name]
		slices.SortFunc(sites, func(a, b dupTestSite) int {
			return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
		})
		for i, site := range sites {
			if !touchedFiles[site.file] {
				continue
			}
			other, ok := firstOverlappingSite(sites, i)
			if !ok {
				continue
			}
			rep.addTestIssue(testIssue{
				file:     site.file,
				line:     site.line,
				symbol:   name,
				rule:     "T4-duplicate",
				detail:   fmt.Sprintf("FAIL (duplicates %s:%d in package %s; rename one test)", path.Base(other.file), other.line, other.pkgName),
				severity: "FAIL",
			})
		}
	}
}

func firstOverlappingSite(sites []dupTestSite, selfIdx int) (dupTestSite, bool) {
	self := sites[selfIdx]
	for j, other := range sites {
		if j == selfIdx {
			continue
		}
		if buildConstraintsOverlap(self.constraint, other.constraint) {
			return other, true
		}
	}
	return dupTestSite{}, false
}

func parseDupTestFile(relPath string, src []byte) ([]dupTestSite, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", relPath, err)
	}
	if ast.IsGenerated(file) {
		return nil, nil
	}

	pkgName := ""
	if file.Name != nil {
		pkgName = file.Name.Name
	}
	expr := parseFileBuildConstraint(relPath, file)
	aliases, dotImport := testingImportAliases(file)

	var sites []dupTestSite
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !isGoTestingEntryFunc(fn, aliases, dotImport) {
			continue
		}
		sites = append(sites, dupTestSite{
			file:       relPath,
			line:       fset.Position(fn.Pos()).Line,
			name:       fn.Name.Name,
			pkgName:    pkgName,
			constraint: expr,
		})
	}
	return sites, nil
}

func testingImportAliases(file *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImport := false
	for _, imp := range file.Imports {
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil || val != "testing" {
			continue
		}
		if imp.Name == nil {
			aliases["testing"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			dotImport = true
		default:
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImport
}

func isGoTestingEntryFunc(fn *ast.FuncDecl, aliases map[string]bool, dotImport bool) bool {
	if fn == nil || fn.Recv != nil || fn.Body == nil || fn.Name == nil {
		return false
	}
	name := fn.Name.Name
	switch {
	case name == "TestMain":
		return isSingleTestingPtrParam(fn.Type, aliases, dotImport, "M")
	case isGoTestNameWithPrefix(name, "Test"):
		return isSingleTestingPtrParam(fn.Type, aliases, dotImport, "T")
	case isGoTestNameWithPrefix(name, "Benchmark"):
		return isSingleTestingPtrParam(fn.Type, aliases, dotImport, "B")
	case isGoTestNameWithPrefix(name, "Fuzz"):
		return isSingleTestingPtrParam(fn.Type, aliases, dotImport, "F")
	case isGoTestNameWithPrefix(name, "Example"):
		return isZeroParamNoResult(fn.Type)
	default:
		return false
	}
}

func isGoTestNameWithPrefix(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

func isZeroParamNoResult(ft *ast.FuncType) bool {
	if ft == nil || hasTypeParams(ft) {
		return false
	}
	return fieldListCount(ft.Params) == 0 && fieldListCount(ft.Results) == 0
}

func isSingleTestingPtrParam(ft *ast.FuncType, aliases map[string]bool, dotImport bool, typeName string) bool {
	if ft == nil || hasTypeParams(ft) {
		return false
	}
	if fieldListCount(ft.Params) != 1 || fieldListCount(ft.Results) != 0 {
		return false
	}
	star, ok := ast.Unparen(ft.Params.List[0].Type).(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := ast.Unparen(star.X).(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		return ok && aliases[id.Name] && x.Sel.Name == typeName
	case *ast.Ident:
		return dotImport && x.Name == typeName
	default:
		return false
	}
}

func hasTypeParams(ft *ast.FuncType) bool {
	return ft.TypeParams != nil && len(ft.TypeParams.List) > 0
}

func fieldListCount(fl *ast.FieldList) int {
	if fl == nil {
		return 0
	}
	n := 0
	for _, f := range fl.List {
		if len(f.Names) == 0 {
			n++
		} else {
			n += len(f.Names)
		}
	}
	return n
}

func parseFileBuildConstraint(relPath string, file *ast.File) constraint.Expr {
	return andConstraint(parseHeaderBuildConstraint(file), parseFilenameBuildConstraint(relPath))
}

func parseHeaderBuildConstraint(file *ast.File) constraint.Expr {
	if file == nil {
		return nil
	}
	var goBuild constraint.Expr
	var plusBuild constraint.Expr
	for _, cg := range file.Comments {
		if cg.End() >= file.Package {
			break
		}
		goBuild, plusBuild = scanHeaderCommentGroup(cg, cg == file.Doc, goBuild, plusBuild)
	}
	if goBuild != nil {
		return goBuild
	}
	return plusBuild
}

func scanHeaderCommentGroup(cg *ast.CommentGroup, isPkgDoc bool, goBuild, plusBuild constraint.Expr) (constraint.Expr, constraint.Expr) {
	for _, c := range cg.List {
		if constraint.IsGoBuild(c.Text) {
			if expr, err := constraint.Parse(c.Text); err == nil && goBuild == nil {
				goBuild = expr
			}
			continue
		}
		if !isPkgDoc && constraint.IsPlusBuild(c.Text) {
			if expr, err := constraint.Parse(c.Text); err == nil {
				plusBuild = andConstraint(plusBuild, expr)
			}
		}
	}
	return goBuild, plusBuild
}

func parseFilenameBuildConstraint(relPath string) constraint.Expr {
	base := path.Base(relPath)
	if !strings.HasSuffix(base, "_test.go") {
		return nil
	}
	stem := strings.TrimSuffix(base, "_test.go")
	parts := strings.Split(stem, "_")
	n := len(parts)
	if n < 2 {
		return nil
	}
	last := parts[n-1]
	if n >= 3 && knownGOOS[parts[n-2]] && knownGOARCH[last] {
		return &constraint.AndExpr{
			X: &constraint.TagExpr{Tag: parts[n-2]},
			Y: &constraint.TagExpr{Tag: last},
		}
	}
	if knownGOOS[last] || knownGOARCH[last] {
		return &constraint.TagExpr{Tag: last}
	}
	return nil
}

func andConstraint(a, b constraint.Expr) constraint.Expr {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &constraint.AndExpr{X: a, Y: b}
}

func buildConstraintsOverlap(a, b constraint.Expr) bool {
	if a == nil && b == nil {
		return true
	}
	tags := make(map[string]bool)
	collectConstraintTags(a, tags)
	collectConstraintTags(b, tags)

	goosList, goarchList, extraTags := classifyConstraintTags(tags)
	if len(extraTags) > maxConstraintExtraTags {
		return true
	}

	combos := 1 << len(extraTags)
	for _, goos := range goosList {
		for _, goarch := range goarchList {
			if evalConstraintPairForTarget(a, b, goos, goarch, extraTags, combos) {
				return true
			}
		}
	}
	return false
}

func matchesTargetOSOrArch(goos, goarch, tag string) bool {
	if tag == goos || tag == goarch {
		return true
	}
	switch goos {
	case "android":
		return tag == "linux"
	case "ios":
		return tag == "darwin"
	case "illumos":
		return tag == "solaris"
	default:
		return false
	}
}

func evalConstraintPairForTarget(a, b constraint.Expr, goos, goarch string, extraTags []string, combos int) bool {
	isUnix := unixGOOS[goos]
	for mask := range combos {
		eval := func(tag string) bool {
			if matchesTargetOSOrArch(goos, goarch, tag) {
				return true
			}
			if tag == "unix" {
				return isUnix
			}
			if tag == "ignore" {
				return false
			}
			for idx, extra := range extraTags {
				if tag == extra {
					return (mask & (1 << idx)) != 0
				}
			}
			return false
		}
		if (a == nil || a.Eval(eval)) && (b == nil || b.Eval(eval)) {
			return true
		}
	}
	return false
}

func collectConstraintTags(expr constraint.Expr, out map[string]bool) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *constraint.TagExpr:
		out[e.Tag] = true
	case *constraint.NotExpr:
		collectConstraintTags(e.X, out)
	case *constraint.AndExpr:
		collectConstraintTags(e.X, out)
		collectConstraintTags(e.Y, out)
	case *constraint.OrExpr:
		collectConstraintTags(e.X, out)
		collectConstraintTags(e.Y, out)
	}
}

func classifyConstraintTags(tags map[string]bool) (goosList, goarchList, extraTags []string) {
	goosSet := make(map[string]bool, len(baseTargetGOOS))
	for _, osName := range baseTargetGOOS {
		goosSet[osName] = true
	}
	goarchSet := make(map[string]bool, len(baseTargetGOARCH))
	for _, archName := range baseTargetGOARCH {
		goarchSet[archName] = true
	}
	for tag := range tags {
		switch {
		case knownGOOS[tag]:
			goosSet[tag] = true
		case knownGOARCH[tag]:
			goarchSet[tag] = true
		case tag == "unix" || tag == "ignore":
		default:
			extraTags = append(extraTags, tag)
		}
	}
	for osName := range goosSet {
		goosList = append(goosList, osName)
	}
	for archName := range goarchSet {
		goarchList = append(goarchList, archName)
	}
	slices.Sort(goosList)
	slices.Sort(goarchList)
	slices.Sort(extraTags)
	return goosList, goarchList, extraTags
}
