package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/build"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

var defaultMatrixTargets = []string{
	"darwin/arm64",
	"linux/amd64",
	"linux/arm64",
	"windows/amd64",
	"js/wasm",
	"android/arm64",
	"ios/arm64",
}

var defaultSpecialTestTags = []string{
	"ambi_wayland_test",
	"ambigpu",
	"ambi_atspi_bench",
	"ambi_metrics",
	"ambi_layoutcheck",
	"ambi_accesskit_bench",
	"ambi_gpufault",
}

var darwinArm64ExtraTags = []string{
	"ambi_metal_native",
	"ambi_metal_native,ambi_gpufault",
	"ambi_metrics,ambi_metal_native",
}

// matrixPlan is the immutable cross-platform build/vet/test-compile plan built
// once from an in-memory read-only repository snapshot (zero `go list` calls).
type matrixPlan struct {
	repoDir    string
	modulePath string
	hostTriple string
	targets    []targetPlan
}

type targetPlan struct {
	target    string
	goos      string
	goarch    string
	isIOS     bool
	runVet    bool
	iosPkgs   []string
	baseTests [][]string
	tagJobs   []tagJobPlan
	skipped   []skippedTag
}

type tagJobPlan struct {
	tags          string
	buildPkgs     []string
	mainBuildPkgs []string
	testBatches   [][]string
	// revDepCount tracks reverse-dependent packages added due to prod file diffs.
	revDepCount int
}

type skippedTag struct {
	tags   string
	reason string // "matches-base" or "matches:<other-tag>"
}

type pkgSnapshot struct {
	importPath   string
	name         string
	goFiles      []string
	cgoFiles     []string
	testGoFiles  []string
	xTestGoFiles []string
	sFiles       []string
	nativeFiles  []string
	imports      []string
	testImports  []string
}

func (p pkgSnapshot) hasTests() bool {
	return len(p.testGoFiles) > 0 || len(p.xTestGoFiles) > 0
}

func (p pkgSnapshot) prodEqual(other pkgSnapshot) bool {
	return p.name == other.name &&
		slices.Equal(p.goFiles, other.goFiles) &&
		slices.Equal(p.cgoFiles, other.cgoFiles) &&
		slices.Equal(p.sFiles, other.sFiles) &&
		slices.Equal(p.nativeFiles, other.nativeFiles)
}

func (p pkgSnapshot) testEqual(other pkgSnapshot) bool {
	return slices.Equal(p.testGoFiles, other.testGoFiles) &&
		slices.Equal(p.xTestGoFiles, other.xTestGoFiles)
}

// repoVFS is an immutable in-memory directory and source snapshot of a single
// Go module tree, shared read-only across all target/tag evaluations.
type repoVFS struct {
	root    string
	pkgDirs []pkgDirEntry
	dirs    map[string][]fs.FileInfo
	files   map[string][]byte
}

type pkgDirEntry struct {
	dir        string
	importPath string
}

type memFileInfo struct {
	name  string
	size  int64
	isDir bool
}

func (fi memFileInfo) Name() string       { return fi.name }
func (fi memFileInfo) Size() int64        { return fi.size }
func (fi memFileInfo) Mode() fs.FileMode  { return 0o444 }
func (fi memFileInfo) ModTime() time.Time { return time.Time{} }
func (fi memFileInfo) IsDir() bool        { return fi.isDir }
func (fi memFileInfo) Sys() any           { return nil }

func shouldBufferSourceFile(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".go", ".s", ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx", ".m", ".mm":
		return true
	default:
		return false
	}
}

func shouldSkipDirName(name string) bool {
	return name == ".git" || name == "vendor" || name == "testdata" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func readModulePath(repoDir string) (string, error) {
	goModPath := filepath.Join(repoDir, "go.mod")
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", goModPath, err)
	}
	for rawLine := range strings.Lines(string(data)) {
		line := rawLine
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			mod := strings.Trim(fields[1], "\"`")
			if mod == "" {
				break
			}
			return mod, nil
		}
	}
	return "", fmt.Errorf("%s: missing module directive", goModPath)
}

func scanRepoVFS(repoDir, modulePath string) (*repoVFS, error) {
	absRoot, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}
	absRoot = filepath.Clean(absRoot)
	vfs := &repoVFS{
		root:  absRoot,
		dirs:  make(map[string][]fs.FileInfo, 256),
		files: make(map[string][]byte, 2048),
	}
	if err := vfs.walkDir(absRoot, modulePath, true); err != nil {
		return nil, err
	}
	slices.SortFunc(vfs.pkgDirs, func(a, b pkgDirEntry) int {
		return strings.Compare(a.importPath, b.importPath)
	})
	return vfs, nil
}

func (v *repoVFS) walkDir(dir, importPath string, isRoot bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("readdir %s: %w", dir, err)
	}
	if !isRoot {
		for _, e := range entries {
			if !e.IsDir() && e.Name() == "go.mod" {
				// Nested module: excluded from parent module's ./... pattern.
				return nil
			}
		}
	}
	infos := make([]fs.FileInfo, 0, len(entries))
	hasGoFile := false
	for _, e := range entries {
		name := e.Name()
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			st, statErr := os.Stat(filepath.Join(dir, name))
			if statErr != nil || st.IsDir() {
				// Never follow directory symlinks (matches cmd/go ./... traversal).
				continue
			}
			isDir = false
		}
		if isDir {
			infos = append(infos, memFileInfo{name: name, isDir: true})
			if shouldSkipDirName(name) {
				continue
			}
			subImp := path.Join(importPath, name)
			if err := v.walkDir(filepath.Join(dir, name), subImp, false); err != nil {
				return err
			}
			continue
		}
		var size int64
		fullPath := filepath.Clean(filepath.Join(dir, name))
		if shouldBufferSourceFile(name) {
			data, readErr := os.ReadFile(fullPath)
			if readErr != nil {
				return fmt.Errorf("read %s: %w", fullPath, readErr)
			}
			v.files[fullPath] = data
			size = int64(len(data))
			if strings.HasSuffix(name, ".go") {
				hasGoFile = true
			}
		}
		infos = append(infos, memFileInfo{name: name, size: size, isDir: false})
	}
	v.dirs[filepath.Clean(dir)] = infos
	if hasGoFile {
		v.pkgDirs = append(v.pkgDirs, pkgDirEntry{dir: filepath.Clean(dir), importPath: importPath})
	}
	return nil
}

func isMajorVersionSegment(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' || seg[1] < '1' || seg[1] > '9' || seg == "v1" {
		return false
	}
	for i := 2; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
}

// testBinaryBaseName mirrors cmd/go's basename choice for `go test -c -o dir/`:
// major-version suffixes (/v2, /v3, ...) use the preceding path element.
func testBinaryBaseName(importPath string) string {
	base := path.Base(importPath)
	if isMajorVersionSegment(base) {
		parent := path.Dir(importPath)
		if parent != "." && parent != "/" {
			return path.Base(parent)
		}
	}
	return base
}

func expandAMD64ToolTags(level string) []string {
	if level == "" {
		level = "v1"
	}
	maxVer := 1
	if len(level) == 2 && level[0] == 'v' && level[1] >= '1' && level[1] <= '4' {
		maxVer = int(level[1] - '0')
	}
	out := make([]string, 0, maxVer)
	for v := 1; v <= maxVer; v++ {
		out = append(out, "amd64.v"+strconv.Itoa(v))
	}
	return out
}

func expandARM64ToolTags(raw string) []string {
	level, _, _ := strings.Cut(raw, ",")
	if level == "" {
		level = "v8.0"
	}
	majorStr, minorStr, ok := strings.Cut(strings.TrimPrefix(level, "v"), ".")
	major, err1 := strconv.Atoi(majorStr)
	minor, err2 := strconv.Atoi(minorStr)
	if !ok || err1 != nil || err2 != nil || minor < 0 || (major != 8 && major != 9) {
		return []string{"arm64." + level}
	}
	var out []string
	if major == 9 {
		for m := 0; m <= minor; m++ {
			out = append(out, fmt.Sprintf("arm64.v9.%d", m))
		}
		for m := 0; m <= minor+5; m++ {
			out = append(out, fmt.Sprintf("arm64.v8.%d", m))
		}
		return out
	}
	for m := 0; m <= minor; m++ {
		out = append(out, fmt.Sprintf("arm64.v8.%d", m))
	}
	return out
}

func parseGoExperimentDwarf5(raw string, goos string) (keepDefaults bool, wantDwarf5 bool) {
	keepDefaults = true
	wantDwarf5 = goos == "linux" || goos == "windows" || goos == "android" || goos == "js"
	if strings.TrimSpace(raw) == "" {
		return keepDefaults, wantDwarf5
	}
	for tok := range strings.SplitSeq(raw, ",") {
		switch strings.TrimSpace(tok) {
		case "none":
			keepDefaults = false
			wantDwarf5 = false
		case "nodwarf5":
			wantDwarf5 = false
		case "dwarf5":
			wantDwarf5 = true
		}
	}
	return keepDefaults, wantDwarf5
}

func normalizeToolTags(defaultTags []string, goos, goarch string) []string {
	if goos == runtime.GOOS && goarch == runtime.GOARCH {
		return slices.Clone(defaultTags)
	}
	keepDefaults, wantDwarf5 := parseGoExperimentDwarf5(os.Getenv("GOEXPERIMENT"), goos)
	out := make([]string, 0, len(defaultTags)+8)
	if keepDefaults {
		for _, tag := range defaultTags {
			switch {
			case strings.HasPrefix(tag, "amd64."),
				strings.HasPrefix(tag, "arm64."),
				strings.HasPrefix(tag, "wasm."),
				tag == "goexperiment.dwarf5",
				tag == "goexperiment.regabiwrappers",
				tag == "goexperiment.regabiargs":
				continue
			default:
				out = append(out, tag)
			}
		}
	}
	if goos != "js" && (goarch == "amd64" || goarch == "arm64") {
		out = append(out, "goexperiment.regabiwrappers", "goexperiment.regabiargs")
	}
	if wantDwarf5 {
		out = append(out, "goexperiment.dwarf5")
	}
	switch goarch {
	case "amd64":
		out = append(out, expandAMD64ToolTags(os.Getenv("GOAMD64"))...)
	case "arm64":
		out = append(out, expandARM64ToolTags(os.Getenv("GOARM64"))...)
	case "wasm":
		out = append(out, "wasm.satconv", "wasm.signext")
	}
	return out
}

func (v *repoVFS) buildContext(goos, goarch string, cgoEnabled bool, tags []string) build.Context {
	ctx := build.Default
	ctx.GOOS = goos
	ctx.GOARCH = goarch
	ctx.CgoEnabled = cgoEnabled
	ctx.ToolTags = normalizeToolTags(build.Default.ToolTags, goos, goarch)
	ctx.Dir = v.root
	ctx.BuildTags = slices.Clone(tags)
	ctx.JoinPath = filepath.Join
	ctx.IsDir = func(p string) bool {
		_, ok := v.dirs[filepath.Clean(p)]
		return ok
	}
	ctx.ReadDir = func(p string) ([]fs.FileInfo, error) {
		infos, ok := v.dirs[filepath.Clean(p)]
		if !ok {
			return nil, os.ErrNotExist
		}
		return infos, nil
	}
	ctx.OpenFile = func(p string) (io.ReadCloser, error) {
		data, ok := v.files[filepath.Clean(p)]
		if !ok {
			return nil, os.ErrNotExist
		}
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	ctx.HasSubdir = func(root, dir string) (string, bool) {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	return ctx
}

func splitBuildTags(raw string) []string {
	var tags []string
	for part := range strings.SplitSeq(raw, ",") {
		if t := strings.TrimSpace(part); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

// evaluateView runs go/build.Context.ImportDir over every candidate directory
// in the in-memory VFS. Any non-NoGoError (including MultiplePackageError and
// syntax or build-constraint errors) fails closed.
func (v *repoVFS) evaluateView(goos, goarch, rawTags string) (map[string]pkgSnapshot, string, error) {
	return v.evaluateViewWithCgo(goos, goarch, false, rawTags)
}

func (v *repoVFS) evaluateViewWithCgo(goos, goarch string, cgoEnabled bool, rawTags string) (map[string]pkgSnapshot, string, error) {
	ctx := v.buildContext(goos, goarch, cgoEnabled, splitBuildTags(rawTags))
	view := make(map[string]pkgSnapshot, len(v.pkgDirs))
	for _, entry := range v.pkgDirs {
		pkg, err := ctx.ImportDir(entry.dir, 0)
		if err != nil {
			if _, ok := errors.AsType[*build.NoGoError](err); ok {
				continue
			}
			return nil, "", fmt.Errorf("%s/%s tags=%q %s: %w", goos, goarch, rawTags, entry.importPath, err)
		}
		testImps := make([]string, 0, len(pkg.TestImports)+len(pkg.XTestImports))
		testImps = append(testImps, pkg.TestImports...)
		testImps = append(testImps, pkg.XTestImports...)
		slices.Sort(testImps)
		testImps = slices.Compact(testImps)
		nativeFiles := make([]string, 0, len(pkg.CFiles)+len(pkg.CXXFiles)+len(pkg.MFiles))
		nativeFiles = append(nativeFiles, pkg.CFiles...)
		nativeFiles = append(nativeFiles, pkg.CXXFiles...)
		nativeFiles = append(nativeFiles, pkg.MFiles...)
		slices.Sort(nativeFiles)
		snap := pkgSnapshot{
			importPath:   entry.importPath,
			name:         pkg.Name,
			goFiles:      slices.Clone(pkg.GoFiles),
			cgoFiles:     slices.Clone(pkg.CgoFiles),
			testGoFiles:  slices.Clone(pkg.TestGoFiles),
			xTestGoFiles: slices.Clone(pkg.XTestGoFiles),
			sFiles:       slices.Clone(pkg.SFiles),
			nativeFiles:  nativeFiles,
			imports:      slices.Clone(pkg.Imports),
			testImports:  testImps,
		}
		slices.Sort(snap.goFiles)
		slices.Sort(snap.cgoFiles)
		slices.Sort(snap.testGoFiles)
		slices.Sort(snap.xTestGoFiles)
		slices.Sort(snap.sFiles)
		slices.Sort(snap.imports)
		view[entry.importPath] = snap
	}
	return view, computeViewSnapshotHash(view), nil
}

func computeViewSnapshotHash(view map[string]pkgSnapshot) string {
	keys := make([]string, 0, len(view))
	for k := range view {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	writeField := func(s string) {
		var lenBuf [8]byte
		n := len(s)
		for i := range 8 {
			lenBuf[i] = byte(n >> (8 * i))
		}
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	writeList := func(items []string) {
		writeField(strconv.Itoa(len(items)))
		for _, item := range items {
			writeField(item)
		}
	}
	for _, k := range keys {
		p := view[k]
		writeField(p.importPath)
		writeField(p.name)
		writeList(p.goFiles)
		writeList(p.cgoFiles)
		writeList(p.testGoFiles)
		writeList(p.xTestGoFiles)
		writeList(p.sFiles)
		writeList(p.nativeFiles)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// batchByBasename partitions pkgs so no two packages in the same batch collide
// in `go test -c -o dir/` (including /vN major-version paths and case-folded
// collisions on case-insensitive filesystems).
func batchByBasename(pkgs []string) [][]string {
	var batches [][]string
	seen := make(map[string]int, len(pkgs))
	for _, pkg := range pkgs {
		if pkg == "" {
			continue
		}
		base := strings.ToLower(testBinaryBaseName(pkg))
		idx := seen[base]
		seen[base] = idx + 1
		for len(batches) <= idx {
			batches = append(batches, nil)
		}
		batches[idx] = append(batches[idx], pkg)
	}
	return batches
}

func computeTagJob(base, tagView map[string]pkgSnapshot, modulePath, tags string) tagJobPlan {
	prodSeeds := make(map[string]bool)
	directChanged := make(map[string]bool)
	for imp := range base {
		basePkg := base[imp]
		tagPkg, ok := tagView[imp]
		if !ok {
			// Package vanished under tag: seed reverse-dep lookup so remaining
			// importers still fail closed during compilation.
			prodSeeds[imp] = true
			continue
		}
		if !basePkg.prodEqual(tagPkg) {
			prodSeeds[imp] = true
			directChanged[imp] = true
		} else if !basePkg.testEqual(tagPkg) {
			directChanged[imp] = true
		}
	}
	for imp := range tagView {
		if _, ok := base[imp]; !ok {
			prodSeeds[imp] = true
			directChanged[imp] = true
		}
	}

	revDeps := make(map[string][]string, len(tagView))
	for imp := range tagView {
		pkg := tagView[imp]
		for _, dep := range pkg.imports {
			if dep == modulePath || strings.HasPrefix(dep, modulePath+"/") {
				revDeps[dep] = append(revDeps[dep], imp)
			}
		}
	}
	// Track BFS visitation independently of directChanged so test-only changes
	// in an intermediate package never truncate multi-hop prod reverse deps.
	visited := maps.Clone(prodSeeds)
	revAffected := make(map[string]bool)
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
			if !directChanged[importer] {
				revAffected[importer] = true
			}
			queue = append(queue, importer)
		}
	}

	imps := make([]string, 0, len(tagView))
	for imp := range tagView {
		imps = append(imps, imp)
	}
	slices.Sort(imps)

	job := tagJobPlan{tags: tags}
	var testPkgs []string
	for _, imp := range imps {
		pkg := tagView[imp]
		if directChanged[imp] {
			switch {
			case pkg.hasTests():
				testPkgs = append(testPkgs, imp)
			case pkg.name == "main":
				job.mainBuildPkgs = append(job.mainBuildPkgs, imp)
			default:
				job.buildPkgs = append(job.buildPkgs, imp)
			}
			continue
		}
		if revAffected[imp] {
			job.revDepCount++
			if pkg.name == "main" {
				job.mainBuildPkgs = append(job.mainBuildPkgs, imp)
			} else {
				job.buildPkgs = append(job.buildPkgs, imp)
			}
		}
	}
	job.testBatches = batchByBasename(testPkgs)
	return job
}

func targetTagsFor(goos, goarch string) []string {
	tags := slices.Clone(defaultSpecialTestTags)
	if goos == "darwin" && goarch == "arm64" {
		tags = append(tags, darwinArm64ExtraTags...)
	}
	return tags
}

func buildMatrixPlan(repoDir string, targets []string, hostTriple string) (*matrixPlan, error) {
	modulePath, err := readModulePath(repoDir)
	if err != nil {
		return nil, err
	}
	vfs, err := scanRepoVFS(repoDir, modulePath)
	if err != nil {
		return nil, err
	}
	plan := &matrixPlan{
		repoDir:    vfs.root,
		modulePath: modulePath,
		hostTriple: hostTriple,
		targets:    make([]targetPlan, 0, len(targets)),
	}
	for _, target := range targets {
		tp, err := planTarget(vfs, modulePath, hostTriple, target)
		if err != nil {
			return nil, err
		}
		plan.targets = append(plan.targets, tp)
	}
	return plan, nil
}

func planTarget(vfs *repoVFS, modulePath, hostTriple, target string) (targetPlan, error) {
	goos, goarch, ok := strings.Cut(target, "/")
	if !ok || goos == "" || goarch == "" {
		return targetPlan{}, fmt.Errorf("check.sh: invalid target %q", target)
	}
	baseView, baseHash, err := vfs.evaluateView(goos, goarch, "")
	if err != nil {
		return targetPlan{}, err
	}
	tp := targetPlan{
		target: target,
		goos:   goos,
		goarch: goarch,
		isIOS:  goos == "ios",
		runVet: goos+"/"+goarch+"/0" != hostTriple,
	}
	if tp.isIOS {
		for imp := range baseView {
			pkg := baseView[imp]
			if pkg.name != "main" && len(pkg.goFiles) > 0 {
				tp.iosPkgs = append(tp.iosPkgs, imp)
			}
		}
		slices.Sort(tp.iosPkgs)
		if len(tp.iosPkgs) == 0 {
			return targetPlan{}, fmt.Errorf("check.sh: %s package list is empty", target)
		}
		return tp, nil
	}

	var baseTestPkgs []string
	for imp := range baseView {
		pkg := baseView[imp]
		if pkg.hasTests() {
			baseTestPkgs = append(baseTestPkgs, imp)
		}
	}
	slices.Sort(baseTestPkgs)
	if len(baseTestPkgs) == 0 {
		return targetPlan{}, fmt.Errorf("check.sh: no default test packages discovered for %s", target)
	}
	tp.baseTests = batchByBasename(baseTestPkgs)

	seenHashes := map[string]string{baseHash: "base"}
	for _, tags := range targetTagsFor(goos, goarch) {
		tagView, tagHash, err := vfs.evaluateView(goos, goarch, tags)
		if err != nil {
			return targetPlan{}, err
		}
		if prior, dup := seenHashes[tagHash]; dup {
			reason := "matches:" + prior
			if prior == "base" {
				reason = "matches-base"
			}
			tp.skipped = append(tp.skipped, skippedTag{tags: tags, reason: reason})
			continue
		}
		seenHashes[tagHash] = tags
		job := computeTagJob(baseView, tagView, modulePath, tags)
		if len(job.buildPkgs) == 0 && len(job.mainBuildPkgs) == 0 && len(job.testBatches) == 0 {
			tp.skipped = append(tp.skipped, skippedTag{tags: tags, reason: "matches-base"})
			continue
		}
		tp.tagJobs = append(tp.tagJobs, job)
	}
	return tp, nil
}

func parseMatrixTargets(raw string, isSet bool) ([]string, error) {
	if !isSet {
		return slices.Clone(defaultMatrixTargets), nil
	}
	normalized := strings.ReplaceAll(raw, ",", " ")
	var targets []string
	for req := range strings.FieldsSeq(normalized) {
		if !slices.Contains(defaultMatrixTargets, req) {
			return nil, fmt.Errorf("check.sh: unknown target in AMBI_CHECK_TARGETS: %s", req)
		}
		targets = append(targets, req)
	}
	if len(targets) == 0 {
		return nil, errors.New("check.sh: AMBI_CHECK_TARGETS must not be empty")
	}
	return targets, nil
}

func resolveMatrixJobs(raw string, ncpu int) (int, error) {
	if ncpu < 1 {
		ncpu = 4
	}
	if raw == "" {
		switch {
		case ncpu <= 2:
			return 1, nil
		case ncpu <= 4:
			return 2, nil
		case ncpu <= 8:
			return 3, nil
		default:
			return 4, nil
		}
	}
	n := 0
	for i := range len(raw) {
		c := raw[i]
		if c < '0' || c > '9' || (i == 0 && c == '0') {
			return 0, fmt.Errorf("check.sh: invalid AMBI_CHECK_JOBS=%s (expected positive integer)", raw)
		}
		n = n*10 + int(c-'0')
	}
	if n < 1 {
		return 0, fmt.Errorf("check.sh: invalid AMBI_CHECK_JOBS=%s (expected positive integer)", raw)
	}
	return n, nil
}
