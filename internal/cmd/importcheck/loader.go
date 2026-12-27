package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
)

const iosNoCgoLinkErr = "ios/arm64 requires external (cgo) linking, but cgo is not enabled"

type target struct {
	goos   string
	goarch string
}

func (t target) String() string {
	return t.goos + "/" + t.goarch
}

func (t target) isDesktop() bool {
	return t.goos == "darwin" || t.goos == "linux" || t.goos == "windows"
}

func (t target) isMobileOrJS() bool {
	return t.goos == "js" || t.goos == "android" || t.goos == "ios"
}

func (t target) isDarwinArm64() bool {
	return t.goos == "darwin" && t.goarch == "arm64"
}

func (t target) isLinuxDesktop() bool {
	return t.goos == "linux" && (t.goarch == "amd64" || t.goarch == "arm64")
}

func (t target) isWindowsDesktop() bool {
	return t.goos == "windows" && (t.goarch == "amd64" || t.goarch == "arm64")
}

var matrixTargets = []target{
	{goos: "darwin", goarch: "arm64"},
	{goos: "linux", goarch: "amd64"},
	{goos: "linux", goarch: "arm64"},
	{goos: "windows", goarch: "amd64"},
	{goos: "windows", goarch: "arm64"},
	{goos: "js", goarch: "wasm"},
	{goos: "android", goarch: "arm64"},
	{goos: "ios", goarch: "arm64"},
}

type loadSpec struct {
	target     target
	tags       string
	cgoEnabled string
}

func (s loadSpec) label() string {
	tags := s.tags
	if tags == "" {
		tags = "default"
	}
	if s.cgoEnabled == "1" {
		return tags + ",cgo=1"
	}
	return tags
}

type pkgError struct {
	Err string `json:"Err"`
}

type pkgInfo struct {
	ImportPath   string     `json:"ImportPath"`
	Name         string     `json:"Name"`
	ForTest      string     `json:"ForTest"`
	Imports      []string   `json:"Imports"`
	Deps         []string   `json:"Deps"`
	TestGoFiles  []string   `json:"TestGoFiles"`
	TestImports  []string   `json:"TestImports"`
	XTestImports []string   `json:"XTestImports"`
	TestDeps     []string   `json:"-"`
	CgoFiles     []string   `json:"CgoFiles"`
	Error        *pkgError  `json:"Error"`
	DepsErrors   []pkgError `json:"DepsErrors"`
}

type goListFunc func(ctx context.Context, dir string, spec loadSpec, withErrFlag bool, extraArgs, patterns []string) ([]pkgInfo, error)

// goListFn is the package-loader seam used by runGoList and overridden in white-box tests.
var goListFn goListFunc = execGoListWithArgs

type loadedSet struct {
	spec loadSpec
	pkgs []pkgInfo
}

type matrixLoader func(ctx context.Context, dir string, specs []loadSpec) ([]loadedSet, error)

func buildLoadSpecs() []loadSpec {
	var specs []loadSpec
	for _, t := range matrixTargets {
		tags := []string{"", "ambi_dev", "ambi_metrics"}
		if t.isDarwinArm64() {
			tags = append(tags, "ambi_metal_native", "ambi_metrics,ambi_metal_native")
		}
		if t.isWindowsDesktop() {
			tags = append(tags, "ambi_d3d11_native", "ambi_metrics,ambi_d3d11_native")
		}
		if t.goos == "js" {
			tags = append(tags, "ambi_web_no_gofont")
		}
		for _, tag := range tags {
			specs = append(specs, loadSpec{target: t, tags: tag, cgoEnabled: "0"})
			if t.isDesktop() {
				specs = append(specs, loadSpec{target: t, tags: tag, cgoEnabled: "1"})
			}
		}
	}
	return specs
}

func defaultLoadMatrix(ctx context.Context, dir string, specs []loadSpec) ([]loadedSet, error) {
	results := make([]loadedSet, len(specs))
	errs := make([]error, len(specs))

	workers := min(max(runtime.GOMAXPROCS(0), 2), 8)
	workers = min(workers, len(specs))

	jobs := make(chan int, len(specs))
	for i := range specs {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for idx := range jobs {
				pkgs, err := runGoList(ctx, dir, specs[idx])
				if err != nil {
					errs[idx] = err
					continue
				}
				results[idx] = loadedSet{spec: specs[idx], pkgs: pkgs}
			}
		})
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

func runGoList(ctx context.Context, dir string, spec loadSpec) ([]pkgInfo, error) {
	return runGoListWith(ctx, dir, spec, goListFn)
}

func runGoListWith(ctx context.Context, dir string, spec loadSpec, listFn goListFunc) ([]pkgInfo, error) {
	allowIOSMainErr := spec.target.goos == "ios" && spec.target.goarch == "arm64" && spec.cgoEnabled == "0"
	pkgs, err := listFn(ctx, dir, spec, allowIOSMainErr, nil, []string{"./..."})
	if err != nil {
		return nil, err
	}
	iosMainImports, err := validateLoadedPackages(spec, pkgs)
	if err != nil {
		return nil, err
	}
	if len(iosMainImports) > 0 {
		// Re-check imported library packages without -e so missing packages,
		// dependency errors, or import cycles referenced by an ios/arm64 main
		// package are never masked by the main-linking error tolerance.
		closure, err := listFn(ctx, dir, spec, false, nil, iosMainImports)
		if err != nil {
			return nil, fmt.Errorf("ios main import closure (%s %s): %w", spec.target, spec.label(), err)
		}
		if err := validateImportClosure(spec, "ios main import closure", closure); err != nil {
			return nil, err
		}
	}
	corePkgs, coreTargetSet := collectCorePackages(pkgs)
	if len(corePkgs) == 0 {
		return pkgs, nil
	}
	testPkgs, err := listFn(ctx, dir, spec, allowIOSMainErr, []string{"-test"}, corePkgs)
	if err != nil {
		return nil, err
	}
	iosTestImports, err := validateCoreTestPackages(spec, testPkgs, coreTargetSet)
	if err != nil {
		return nil, err
	}
	if len(iosTestImports) > 0 {
		closure, err := listFn(ctx, dir, spec, false, nil, iosTestImports)
		if err != nil {
			return nil, fmt.Errorf("ios core test import closure (%s %s): %w", spec.target, spec.label(), err)
		}
		if err := validateImportClosure(spec, "ios core test import closure", closure); err != nil {
			return nil, err
		}
	}
	mergeCoreTestDeps(pkgs, testPkgs, coreTargetSet)
	return pkgs, nil
}

func collectCorePackages(pkgs []pkgInfo) ([]string, map[string]int) {
	var corePkgs []string
	var targetSet map[string]int
	for i := range pkgs {
		ip := pkgs[i].ImportPath
		if !matchesTree(ip, modPrefix+"/core") {
			continue
		}
		if targetSet == nil {
			targetSet = make(map[string]int)
		}
		targetSet[ip] = i
		corePkgs = append(corePkgs, ip)
	}
	return corePkgs, targetSet
}

func isSyntheticTestVariant(imp string) bool {
	return strings.Contains(imp, " [") && strings.HasSuffix(imp, "]")
}

func execGoListWithArgs(ctx context.Context, dir string, spec loadSpec, withErrFlag bool, extraArgs, patterns []string) ([]pkgInfo, error) {
	args := []string{"list"}
	if withErrFlag {
		// ios/arm64 rejects linking main packages without cgo; -e still reports
		// their metadata so validateLoadedPackages can enforce the exact error.
		args = append(args, "-e")
	}
	if len(extraArgs) > 0 {
		args = append(args, extraArgs...)
	}
	if spec.tags != "" {
		args = append(args, "-tags", spec.tags)
	}
	args = append(args, "-json")
	args = append(args, patterns...)

	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = withEnvOverrides(os.Environ(), map[string]string{
		"GOOS":        spec.target.goos,
		"GOARCH":      spec.target.goarch,
		"CGO_ENABLED": spec.cgoEnabled,
	})

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("go list (%s %s): %w: %s", spec.target, spec.label(), err, msg)
		}
		return nil, fmt.Errorf("go list (%s %s): %w", spec.target, spec.label(), err)
	}

	pkgs, err := decodePackages(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("decode go list (%s %s): %w", spec.target, spec.label(), err)
	}
	return pkgs, nil
}

func decodePackages(data []byte) ([]pkgInfo, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var pkgs []pkgInfo
	for {
		var p pkgInfo
		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func validateLoadedPackages(spec loadSpec, pkgs []pkgInfo) ([]string, error) {
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("go list returned no packages (%s %s)", spec.target, spec.label())
	}
	allowIOSMainErr := spec.target.goos == "ios" && spec.target.goarch == "arm64" && spec.cgoEnabled == "0"
	var iosMainImports []string
	for i := range pkgs {
		p := &pkgs[i]
		if len(p.DepsErrors) > 0 {
			return nil, fmt.Errorf("go list dependency error (%s %s) in %s: %s", spec.target, spec.label(), p.ImportPath, p.DepsErrors[0].Err)
		}
		if p.Error == nil {
			continue
		}
		if !allowIOSMainErr || p.Name != "main" || p.Error.Err != iosNoCgoLinkErr {
			return nil, fmt.Errorf("go list package error (%s %s) in %s (name=%q): %s", spec.target, spec.label(), p.ImportPath, p.Name, p.Error.Err)
		}
		for _, imp := range p.Imports {
			if imp == "C" {
				return nil, fmt.Errorf("ios/arm64 main package %s must not import C", p.ImportPath)
			}
			iosMainImports = append(iosMainImports, imp)
		}
	}
	if len(iosMainImports) == 0 {
		return nil, nil
	}
	slices.Sort(iosMainImports)
	return slices.Compact(iosMainImports), nil
}

func validateImportClosure(spec loadSpec, kind string, pkgs []pkgInfo) error {
	if len(pkgs) == 0 {
		return fmt.Errorf("%s returned no packages (%s %s)", kind, spec.target, spec.label())
	}
	for i := range pkgs {
		p := &pkgs[i]
		if len(p.DepsErrors) > 0 {
			return fmt.Errorf("%s dependency error (%s %s) in %s: %s", kind, spec.target, spec.label(), p.ImportPath, p.DepsErrors[0].Err)
		}
		if p.Error != nil {
			return fmt.Errorf("%s package error (%s %s) in %s (name=%q): %s", kind, spec.target, spec.label(), p.ImportPath, p.Name, p.Error.Err)
		}
	}
	return nil
}

func validateCoreTestPackages(spec loadSpec, testPkgs []pkgInfo, coreTargetSet map[string]int) ([]string, error) {
	if len(testPkgs) == 0 {
		return nil, fmt.Errorf("go list -test returned no packages (%s %s)", spec.target, spec.label())
	}
	allowIOSMainErr := spec.target.goos == "ios" && spec.target.goarch == "arm64" && spec.cgoEnabled == "0"
	validByPath := make(map[string]*pkgInfo, len(testPkgs))
	var iosTestMains []*pkgInfo

	for i := range testPkgs {
		tp := &testPkgs[i]
		if len(tp.DepsErrors) > 0 {
			return nil, fmt.Errorf("go list -test dependency error (%s %s) in %s: %s", spec.target, spec.label(), tp.ImportPath, tp.DepsErrors[0].Err)
		}
		if tp.Error != nil {
			target, hasTestSuffix := strings.CutSuffix(tp.ImportPath, ".test")
			_, isCoreTarget := coreTargetSet[target]
			if !allowIOSMainErr || tp.Name != "main" || tp.Error.Err != iosNoCgoLinkErr || !hasTestSuffix || !isCoreTarget {
				return nil, fmt.Errorf("go list -test package error (%s %s) in %s (name=%q): %s", spec.target, spec.label(), tp.ImportPath, tp.Name, tp.Error.Err)
			}
			iosTestMains = append(iosTestMains, tp)
			continue
		}
		validByPath[tp.ImportPath] = tp
		if (tp.ForTest != "" || isSyntheticTestVariant(tp.ImportPath)) && slices.Contains(tp.Imports, "C") {
			return nil, fmt.Errorf("core test variant %s must not import C", tp.ImportPath)
		}
	}
	return collectIOSTestImports(iosTestMains, validByPath)
}

func collectIOSTestImports(iosTestMains []*pkgInfo, validByPath map[string]*pkgInfo) ([]string, error) {
	if len(iosTestMains) == 0 {
		return nil, nil
	}
	var iosTestImports []string
	visited := make(map[string]bool)
	for _, tp := range iosTestMains {
		for _, imp := range tp.Imports {
			if imp == "C" {
				return nil, fmt.Errorf("ios/arm64 test main package %s must not import C", tp.ImportPath)
			}
			if !isSyntheticTestVariant(imp) {
				iosTestImports = append(iosTestImports, imp)
				continue
			}
			variant, ok := validByPath[imp]
			if !ok {
				return nil, fmt.Errorf("ios/arm64 test main package %s references missing synthetic test variant %q", tp.ImportPath, imp)
			}
			var err error
			iosTestImports, err = appendVariantRealImports(iosTestImports, variant, validByPath, visited)
			if err != nil {
				return nil, err
			}
		}
	}
	if len(iosTestImports) == 0 {
		return nil, nil
	}
	slices.Sort(iosTestImports)
	return slices.Compact(iosTestImports), nil
}

func appendVariantRealImports(dst []string, variant *pkgInfo, validByPath map[string]*pkgInfo, visited map[string]bool) ([]string, error) {
	if visited[variant.ImportPath] {
		return dst, nil
	}
	visited[variant.ImportPath] = true
	for _, imp := range variant.Imports {
		if imp == "C" {
			return nil, fmt.Errorf("ios/arm64 test variant %s must not import C", variant.ImportPath)
		}
		if !isSyntheticTestVariant(imp) {
			dst = append(dst, imp)
			continue
		}
		nested, ok := validByPath[imp]
		if !ok {
			return nil, fmt.Errorf("ios/arm64 test variant %s references missing synthetic test variant %q", variant.ImportPath, imp)
		}
		var err error
		dst, err = appendVariantRealImports(dst, nested, validByPath, visited)
		if err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func mergeCoreTestDeps(pkgs []pkgInfo, testPkgs []pkgInfo, coreTargetSet map[string]int) {
	depsByIdx := make(map[int][]string, len(coreTargetSet))
	for i := range testPkgs {
		tp := &testPkgs[i]
		target := tp.ForTest
		if target == "" && tp.Name == "main" {
			if trimmed, ok := strings.CutSuffix(tp.ImportPath, ".test"); ok {
				target = trimmed
			}
		}
		if target == "" {
			continue
		}
		idx, ok := coreTargetSet[target]
		if !ok {
			continue
		}
		dst := depsByIdx[idx]
		for _, imp := range tp.Imports {
			if !isSyntheticTestVariant(imp) {
				dst = append(dst, imp)
			}
		}
		for _, dep := range tp.Deps {
			if !isSyntheticTestVariant(dep) {
				dst = append(dst, dep)
			}
		}
		depsByIdx[idx] = dst
	}
	for idx, deps := range depsByIdx {
		if len(deps) == 0 {
			continue
		}
		slices.Sort(deps)
		pkgs[idx].TestDeps = slices.Compact(deps)
	}
}

func withEnvOverrides(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replace := overrides[k]; replace {
				continue
			}
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}
