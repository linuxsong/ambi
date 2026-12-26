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
	Imports      []string   `json:"Imports"`
	Deps         []string   `json:"Deps"`
	TestGoFiles  []string   `json:"TestGoFiles"`
	TestImports  []string   `json:"TestImports"`
	XTestImports []string   `json:"XTestImports"`
	CgoFiles     []string   `json:"CgoFiles"`
	Error        *pkgError  `json:"Error"`
	DepsErrors   []pkgError `json:"DepsErrors"`
}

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
	allowIOSMainErr := spec.target.goos == "ios" && spec.target.goarch == "arm64" && spec.cgoEnabled == "0"
	pkgs, err := execGoList(ctx, dir, spec, allowIOSMainErr, []string{"./..."})
	if err != nil {
		return nil, err
	}
	iosMainImports, err := validateLoadedPackages(spec, pkgs)
	if err != nil {
		return nil, err
	}
	if len(iosMainImports) == 0 {
		return pkgs, nil
	}
	// Re-check imported library packages without -e so missing packages,
	// dependency errors, or import cycles referenced by an ios/arm64 main
	// package are never masked by the main-linking error tolerance.
	closure, err := execGoList(ctx, dir, spec, false, iosMainImports)
	if err != nil {
		return nil, fmt.Errorf("ios main import closure (%s %s): %w", spec.target, spec.label(), err)
	}
	if err := validateImportClosure(spec, closure); err != nil {
		return nil, err
	}
	return pkgs, nil
}

func execGoList(ctx context.Context, dir string, spec loadSpec, withErrFlag bool, patterns []string) ([]pkgInfo, error) {
	args := []string{"list"}
	if withErrFlag {
		// ios/arm64 rejects linking main packages without cgo; -e still reports
		// their metadata so validateLoadedPackages can enforce the exact error.
		args = append(args, "-e")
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

func validateImportClosure(spec loadSpec, pkgs []pkgInfo) error {
	if len(pkgs) == 0 {
		return fmt.Errorf("ios main import closure returned no packages (%s %s)", spec.target, spec.label())
	}
	for i := range pkgs {
		p := &pkgs[i]
		if len(p.DepsErrors) > 0 {
			return fmt.Errorf("ios main import closure dependency error (%s %s) in %s: %s", spec.target, spec.label(), p.ImportPath, p.DepsErrors[0].Err)
		}
		if p.Error != nil {
			return fmt.Errorf("ios main import closure package error (%s %s) in %s (name=%q): %s", spec.target, spec.label(), p.ImportPath, p.Name, p.Error.Err)
		}
	}
	return nil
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
