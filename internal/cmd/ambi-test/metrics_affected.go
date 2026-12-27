package main

import (
	"context"
	"fmt"
	"go/build"
	"io"
	"maps"
	"path"
	"slices"
	"strings"
)

func runMetricsAffectedCommand(args, rawEnv []string, repoDir string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "ambi-test metrics-affected: missing package targets")
		return 2
	}
	goos, goarch, cgoStr, err := detectHostEnv(context.Background(), repoDir, rawEnv)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cgoEnabled := cgoStr == "1"
	dirs, err := computeMetricsAffectedDirs(context.Background(), repoDir, goos, goarch, cgoEnabled, rawEnv, args)
	if err != nil {
		fmt.Fprintf(stderr, "ambi-test metrics-affected: %v\n", err)
		return 1
	}
	for _, d := range dirs {
		fmt.Fprintln(stdout, d)
	}
	return 0
}

// computeMetricsAffectedDirs reuses repoVFS and go/build.Context to return
// the sorted subset of requested targets affected by ambi_metrics (including
// UTF-8 BOM, block comments before package, full import paths, and transitive
// reverse dependencies across both base and ambi_metrics import graphs).
// Host-target queries reuse build.Default.ToolTags to avoid spawning `go list`.
func computeMetricsAffectedDirs(ctx context.Context, repoDir, goos, goarch string, cgoEnabled bool, rawEnv, targets []string) ([]string, error) {
	var toolTags []string
	if goos == build.Default.GOOS && goarch == build.Default.GOARCH {
		toolTags = build.Default.ToolTags
	} else {
		var err error
		toolTags, err = resolveTargetToolTags(ctx, repoDir, goos, goarch, rawEnv)
		if err != nil {
			return nil, err
		}
	}
	modPath, err := readModulePath(repoDir)
	if err != nil {
		return nil, err
	}
	vfs, err := scanRepoVFS(repoDir, modPath)
	if err != nil {
		return nil, err
	}
	baseView, _, err := vfs.evaluateViewWithCgo(goos, goarch, cgoEnabled, toolTags, "")
	if err != nil {
		return nil, err
	}
	metricsView, _, err := vfs.evaluateViewWithCgo(goos, goarch, cgoEnabled, toolTags, metricsBuildTag)
	if err != nil {
		return nil, err
	}
	affected := computeMetricsAffectedSet(baseView, metricsView, modPath)
	matched := matchMetricsTargets(modPath, targets, metricsView, affected)
	slices.Sort(matched)
	return slices.Compact(matched), nil
}

func computeMetricsAffectedSet(baseView, metricsView map[string]pkgSnapshot, modPath string) map[string]bool {
	prodSeeds := make(map[string]bool)
	affected := make(map[string]bool)
	for imp := range baseView {
		bp := baseView[imp]
		mp, ok := metricsView[imp]
		if !ok {
			prodSeeds[imp] = true
			continue
		}
		if !bp.prodEqual(mp) {
			prodSeeds[imp] = true
			affected[imp] = true
		} else if !bp.testEqual(mp) {
			affected[imp] = true
		}
	}
	for imp := range metricsView {
		if _, ok := baseView[imp]; !ok {
			prodSeeds[imp] = true
			affected[imp] = true
		}
	}

	// Build reverse-dependency edges across both views and include test imports
	// so packages referencing ambi_metrics-gated constants or helpers (e.g.
	// wayland/input_time_linux.go -> platform.MeasureInputTime) are covered.
	revDeps := make(map[string][]string, len(baseView)+len(metricsView))
	addEdges := func(view map[string]pkgSnapshot) {
		for imp := range view {
			pkg := view[imp]
			for _, dep := range pkg.imports {
				if dep == modPath || strings.HasPrefix(dep, modPath+"/") {
					revDeps[dep] = append(revDeps[dep], imp)
				}
			}
			for _, dep := range pkg.testImports {
				if dep == modPath || strings.HasPrefix(dep, modPath+"/") {
					revDeps[dep] = append(revDeps[dep], imp)
				}
			}
		}
	}
	addEdges(baseView)
	addEdges(metricsView)

	visited := maps.Clone(prodSeeds)
	queue := make([]string, 0, len(prodSeeds))
	for seed := range prodSeeds {
		queue = append(queue, seed)
	}
	slices.Sort(queue)
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		for _, importer := range revDeps[cur] {
			if visited[importer] {
				continue
			}
			visited[importer] = true
			if _, inMetrics := metricsView[importer]; inMetrics {
				affected[importer] = true
			}
			queue = append(queue, importer)
		}
	}
	return affected
}

func importPathToRelDir(modPath, imp string) string {
	if imp == modPath {
		return "."
	}
	if rel, ok := strings.CutPrefix(imp, modPath+"/"); ok {
		return "./" + rel
	}
	return imp
}

func matchMetricsTargets(modPath string, targets []string, metricsView map[string]pkgSnapshot, affected map[string]bool) []string {
	var out []string
	for _, raw := range targets {
		if raw == "" {
			continue
		}
		if raw == "./..." || raw == "..." {
			for imp := range affected {
				if _, ok := metricsView[imp]; ok {
					out = append(out, importPathToRelDir(modPath, imp))
				}
			}
			continue
		}
		if base, ok := strings.CutSuffix(raw, "/..."); ok {
			prefix := resolveTargetImportPath(modPath, base)
			for imp := range affected {
				if _, ok := metricsView[imp]; !ok {
					continue
				}
				if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
					out = append(out, importPathToRelDir(modPath, imp))
				}
			}
			continue
		}
		imp := resolveTargetImportPath(modPath, raw)
		if _, ok := metricsView[imp]; !ok {
			continue
		}
		if affected[imp] {
			out = append(out, importPathToRelDir(modPath, imp))
		}
	}
	return out
}

func resolveTargetImportPath(modPath, raw string) string {
	if raw == modPath || strings.HasPrefix(raw, modPath+"/") {
		return raw
	}
	clean := path.Clean(strings.TrimPrefix(raw, "./"))
	if clean == "." || clean == "" {
		return modPath
	}
	return modPath + "/" + clean
}
