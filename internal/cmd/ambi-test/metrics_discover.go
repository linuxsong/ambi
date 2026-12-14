package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const metricsBuildTag = "ambi_metrics"

// DiscoverMetricsTests scans pkgDir/*_test.go for files matching the host
// GOOS/GOARCH whose build constraint positively requires the ambi_metrics tag
// (excluding !ambi_metrics and unconstrained files) and returns the sorted,
// deduplicated list of top-level `func TestXxx(t *testing.T)` function names.
func DiscoverMetricsTests(pkgDir string) ([]string, error) {
	return DiscoverMetricsTestsForPlatform(pkgDir, runtime.GOOS, runtime.GOARCH)
}

// DiscoverMetricsTestsForPlatform is the platform-parameterized variant of
// DiscoverMetricsTests, filtering out files excluded by goos/goarch filename
// suffixes or build constraints.
func DiscoverMetricsTestsForPlatform(pkgDir, goos, goarch string, extraTags ...string) ([]string, error) {
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, err
	}

	ctx := build.Default
	ctx.GOOS = goos
	ctx.GOARCH = goarch
	if goos == "js" || goos == "android" || goos == "ios" || goos != runtime.GOOS {
		ctx.CgoEnabled = false
	}
	ctx.BuildTags = append([]string{metricsBuildTag}, extraTags...)

	var names []string
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(pkgDir, entry.Name())
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		expr, ok, err := fileBuildConstraint(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !ok || !requiresPositiveTag(expr, metricsBuildTag) {
			continue
		}
		match, err := ctx.MatchFile(pkgDir, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("match %s: %w", path, err)
		}
		if !match {
			continue
		}
		names = append(names, extractTestFuncs(f)...)
	}

	slices.Sort(names)
	return slices.Compact(names), nil
}

// FormatTestRunRegex joins test names into an anchored alternation regex
// `^(TestA|TestB|...)$` suitable for `go test -run`. Returns "" when names is empty.
func FormatTestRunRegex(names []string) string {
	if len(names) == 0 {
		return ""
	}
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}
	return "^(" + strings.Join(quoted, "|") + ")$"
}

func fileBuildConstraint(f *ast.File) (constraint.Expr, bool, error) {
	var goBuild constraint.Expr
	var plusBuild constraint.Expr
	for _, cg := range f.Comments {
		if cg.End() >= f.Package {
			continue
		}
		for _, c := range cg.List {
			if !strings.HasPrefix(c.Text, "//") {
				continue
			}
			line := c.Text
			if constraint.IsGoBuild(line) {
				if goBuild != nil {
					return nil, false, fmt.Errorf("multiple //go:build lines")
				}
				expr, err := constraint.Parse(line)
				if err != nil {
					return nil, false, err
				}
				goBuild = expr
				continue
			}
			if constraint.IsPlusBuild(line) {
				expr, err := constraint.Parse(line)
				if err != nil {
					return nil, false, err
				}
				if plusBuild == nil {
					plusBuild = expr
				} else {
					plusBuild = &constraint.AndExpr{X: plusBuild, Y: expr}
				}
			}
		}
	}
	if goBuild != nil {
		return goBuild, true, nil
	}
	if plusBuild != nil {
		return plusBuild, true, nil
	}
	return nil, false, nil
}

func requiresPositiveTag(expr constraint.Expr, target string) bool {
	tags := collectConstraintTags(expr)
	if !slices.Contains(tags, target) {
		return false
	}
	others := make([]string, 0, len(tags)-1)
	for _, tag := range tags {
		if tag != target {
			others = append(others, tag)
		}
	}
	if len(others) > 14 {
		return evalTriConstraint(expr, target, false) == triFalse &&
			evalTriConstraint(expr, target, true) != triFalse
	}

	seenTrue := false
	total := 1 << len(others)
	env := make(map[string]bool, len(others)+1)
	for mask := range total {
		for i, tag := range others {
			env[tag] = mask&(1<<i) != 0
		}
		env[target] = false
		if expr.Eval(func(t string) bool { return env[t] }) {
			return false
		}
		env[target] = true
		if expr.Eval(func(t string) bool { return env[t] }) {
			seenTrue = true
		}
	}
	return seenTrue
}

func collectConstraintTags(expr constraint.Expr) []string {
	var tags []string
	var walk func(constraint.Expr)
	walk = func(e constraint.Expr) {
		switch n := e.(type) {
		case *constraint.TagExpr:
			tags = append(tags, n.Tag)
		case *constraint.NotExpr:
			walk(n.X)
		case *constraint.AndExpr:
			walk(n.X)
			walk(n.Y)
		case *constraint.OrExpr:
			walk(n.X)
			walk(n.Y)
		}
	}
	walk(expr)
	slices.Sort(tags)
	return slices.Compact(tags)
}

type triVal uint8

const (
	triUnknown triVal = iota
	triFalse
	triTrue
)

func evalTriConstraint(expr constraint.Expr, target string, targetVal bool) triVal {
	switch n := expr.(type) {
	case *constraint.TagExpr:
		if n.Tag != target {
			return triUnknown
		}
		if targetVal {
			return triTrue
		}
		return triFalse
	case *constraint.NotExpr:
		switch evalTriConstraint(n.X, target, targetVal) {
		case triTrue:
			return triFalse
		case triFalse:
			return triTrue
		default:
			return triUnknown
		}
	case *constraint.AndExpr:
		l := evalTriConstraint(n.X, target, targetVal)
		r := evalTriConstraint(n.Y, target, targetVal)
		if l == triFalse || r == triFalse {
			return triFalse
		}
		if l == triTrue && r == triTrue {
			return triTrue
		}
		return triUnknown
	case *constraint.OrExpr:
		l := evalTriConstraint(n.X, target, targetVal)
		r := evalTriConstraint(n.Y, target, targetVal)
		if l == triTrue || r == triTrue {
			return triTrue
		}
		if l == triFalse && r == triFalse {
			return triFalse
		}
		return triUnknown
	default:
		return triUnknown
	}
}

func extractTestFuncs(f *ast.File) []string {
	testingAliases := map[string]bool{}
	dotImport := false
	for _, imp := range f.Imports {
		if imp.Path == nil || imp.Path.Value != `"testing"` {
			continue
		}
		if imp.Name == nil {
			testingAliases["testing"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			dotImport = true
		default:
			testingAliases[imp.Name.Name] = true
		}
	}
	if len(testingAliases) == 0 && !dotImport {
		return nil
	}

	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !isTestFuncName(fn.Name.Name) {
			continue
		}
		if fn.Type.TypeParams != nil && len(fn.Type.TypeParams.List) > 0 {
			continue
		}
		if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
			continue
		}
		if !isTestingTParamList(fn.Type.Params, testingAliases, dotImport) {
			continue
		}
		out = append(out, fn.Name.Name)
	}
	return out
}

func isTestFuncName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	if len(name) == len("Test") {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len("Test"):])
	return !unicode.IsLower(r)
}

func isTestingTParamList(params *ast.FieldList, aliases map[string]bool, dotImport bool) bool {
	if params == nil || len(params.List) != 1 {
		return false
	}
	field := params.List[0]
	if len(field.Names) > 1 {
		return false
	}
	star, ok := field.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		return ok && aliases[id.Name] && x.Sel.Name == "T"
	case *ast.Ident:
		return dotImport && x.Name == "T"
	default:
		return false
	}
}
