// Command structcheck enforces structural invariants over incremental git changes:
//  1. Repeated compound bare guards (>= 3 occurrences of the same >= 3-atom
//     boolean condition within one production Go file).
//  2. Function-level control-flow nesting depth and branch density ratcheting
//     between a git base commit and the working tree (production Go files only).
//  3. Incremental test hygiene on non-testdata *_test.go files (T1 process
//     filenames, T2 added process-named Test/subtest identifiers, T3 advisory
//     warnings for duplicated test harnesses or large fakes, and T4 duplicate
//     top-level Go test/benchmark/fuzz/example names across overlapping build
//     constraints in the same directory).
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type fileCandidate struct {
	beforePath string
	afterPath  string
	hasBefore  bool
	isTest     bool
	newPath    bool
	deleted    bool
}

type targetFilter struct {
	exactFiles map[string]bool
	exactDirs  map[string]bool
	treeDirs   map[string]bool
}

func (f *targetFilter) match(relPath string) bool {
	if f == nil {
		return true
	}
	if f.exactFiles[relPath] {
		return true
	}
	dir := path.Dir(relPath)
	if f.exactDirs[dir] {
		return true
	}
	for prefix := range f.treeDirs {
		if prefix == "." || dir == prefix || strings.HasPrefix(dir, prefix+"/") {
			return true
		}
	}
	return false
}

func cLocaleEnv() []string {
	return append(os.Environ(), "LC_ALL=C")
}

func runGit(ctx context.Context, repoRoot string, args ...string) ([]byte, error) {
	cmdArgs := make([]string, 0, len(args)+2)
	if repoRoot != "" {
		cmdArgs = append(cmdArgs, "-C", repoRoot)
	}
	cmdArgs = append(cmdArgs, args...)
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = cLocaleEnv()
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

func resolveRepoRoot(ctx context.Context, cwd string) (string, error) {
	out, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(string(out))
	resolved, err := filepath.EvalSymlinks(root)
	if err == nil {
		return resolved, nil
	}
	return root, nil
}

func resolveBaseCommit(ctx context.Context, repoRoot, baseRef, baseRev string) (string, error) {
	if baseRev != "" {
		out, err := runGit(ctx, repoRoot, "rev-parse", "--verify", baseRev+"^{commit}")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	out, err := runGit(ctx, repoRoot, "merge-base", baseRef, "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func listModifiedGoFiles(ctx context.Context, repoRoot, baseSHA string, filter *targetFilter) ([]fileCandidate, error) {
	diffOut, err := runGit(ctx, repoRoot, "diff", "-M", "--name-status", "-z", baseSHA, "--", "*.go")
	if err != nil {
		return nil, err
	}
	candidates := parseDiffNameStatus(diffOut)

	untrackedOut, err := runGit(ctx, repoRoot, "ls-files", "-z", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool, len(candidates))
	filtered := make([]fileCandidate, 0, len(candidates))
	for _, c := range candidates {
		if seen[c.afterPath] || !isCandidateGoFile(c.afterPath, filter) {
			continue
		}
		seen[c.afterPath] = true
		filtered = append(filtered, c)
	}
	for raw := range bytes.SplitSeq(untrackedOut, []byte{0}) {
		relPath := filepath.ToSlash(string(raw))
		if relPath == "" || seen[relPath] || !isCandidateGoFile(relPath, filter) {
			continue
		}
		seen[relPath] = true
		filtered = append(filtered, fileCandidate{
			afterPath: relPath,
			hasBefore: false,
			isTest:    isTestGoPath(relPath),
			newPath:   true,
		})
	}
	return filtered, nil
}

func hasPathSegment(relPath, segment string) bool {
	return slices.Contains(strings.Split(relPath, "/"), segment)
}

func isTestGoPath(relPath string) bool {
	return strings.HasSuffix(relPath, "_test.go")
}

func isGovernedTestGoPath(relPath string) bool {
	return isTestGoPath(relPath) && !hasPathSegment(relPath, "testdata")
}

func isNonProductionGoPath(relPath string) bool {
	return isTestGoPath(relPath) || hasPathSegment(relPath, "testdata")
}

func isCandidateGoFile(relPath string, filter *targetFilter) bool {
	if !strings.HasSuffix(relPath, ".go") || hasPathSegment(relPath, "testdata") {
		return false
	}
	return filter.match(relPath)
}

func parseDiffNameStatus(data []byte) []fileCandidate {
	tokens := bytes.Split(data, []byte{0})
	out := make([]fileCandidate, 0, len(tokens)/2)
	for i := 0; i < len(tokens); {
		status := string(tokens[i])
		i++
		if status == "" || i >= len(tokens) {
			break
		}
		kind := status[0]
		if kind == 'R' || kind == 'C' {
			if i+1 >= len(tokens) {
				break
			}
			oldPath := filepath.ToSlash(string(tokens[i]))
			newPath := filepath.ToSlash(string(tokens[i+1]))
			i += 2
			out = appendRenameCopyCandidates(out, kind, oldPath, newPath)
			continue
		}
		filePath := filepath.ToSlash(string(tokens[i]))
		i++
		if kind == 'D' {
			if isGovernedTestGoPath(filePath) {
				out = append(out, fileCandidate{
					beforePath: filePath,
					afterPath:  filePath,
					hasBefore:  true,
					isTest:     true,
					deleted:    true,
				})
			}
			continue
		}
		out = append(out, fileCandidate{
			beforePath: filePath,
			afterPath:  filePath,
			hasBefore:  kind != 'A',
			isTest:     isTestGoPath(filePath),
			newPath:    kind == 'A',
		})
	}
	return out
}

func appendRenameCopyCandidates(out []fileCandidate, kind byte, oldPath, newPath string) []fileCandidate {
	afterIsTest := isTestGoPath(newPath)
	afterGovernedTest := isGovernedTestGoPath(newPath)
	if kind == 'R' && isGovernedTestGoPath(oldPath) && !afterGovernedTest {
		out = append(out, fileCandidate{
			beforePath: oldPath,
			afterPath:  oldPath,
			hasBefore:  true,
			isTest:     true,
			deleted:    true,
		})
	}
	sameDomainBefore := (afterGovernedTest && isGovernedTestGoPath(oldPath)) || (!afterIsTest && !isNonProductionGoPath(oldPath))
	return append(out, fileCandidate{
		beforePath: oldPath,
		afterPath:  newPath,
		hasBefore:  kind == 'R' && sameDomainBefore,
		isTest:     afterIsTest,
		newPath:    kind == 'C' || oldPath != newPath,
	})
}

func readFileAtCommit(ctx context.Context, repoRoot, rev, relPath string) ([]byte, bool, error) {
	spec := rev + ":" + relPath
	existsCmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "cat-file", "-e", spec)
	existsCmd.Env = cLocaleEnv()
	if err := existsCmd.Run(); err != nil {
		if _, revErr := runGit(ctx, repoRoot, "cat-file", "-e", rev+"^{commit}"); revErr != nil {
			return nil, false, revErr
		}
		return nil, false, nil
	}
	blob, err := runGit(ctx, repoRoot, "cat-file", "blob", spec)
	if err != nil {
		return nil, false, err
	}
	return blob, true, nil
}

func buildTargetFilter(ctx context.Context, repoRoot, cwd string, targets []string) (*targetFilter, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	tf := &targetFilter{
		exactFiles: make(map[string]bool),
		exactDirs:  make(map[string]bool),
		treeDirs:   make(map[string]bool),
	}
	var pkgPatterns []string
	for _, raw := range targets {
		if err := addTargetPattern(tf, repoRoot, cwd, raw, &pkgPatterns); err != nil {
			return nil, err
		}
	}
	if len(pkgPatterns) > 0 {
		if err := expandGoPackageDirs(ctx, tf, repoRoot, cwd, pkgPatterns); err != nil {
			return nil, err
		}
	}
	return tf, nil
}

func addTargetPattern(tf *targetFilter, repoRoot, cwd, raw string, pkgPatterns *[]string) error {
	if strings.HasSuffix(raw, "/...") || raw == "..." {
		return addTreePattern(tf, repoRoot, cwd, raw, pkgPatterns)
	}

	abs := raw
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, raw)
	}
	info, statErr := os.Stat(abs)
	if statErr == nil {
		rel, err := toRepoRel(repoRoot, cwd, raw)
		if err != nil {
			return err
		}
		if info.IsDir() {
			tf.exactDirs[rel] = true
		} else {
			tf.exactFiles[rel] = true
		}
		return nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	*pkgPatterns = append(*pkgPatterns, raw)
	return nil
}

func addTreePattern(tf *targetFilter, repoRoot, cwd, raw string, pkgPatterns *[]string) error {
	trimmed := strings.TrimSuffix(raw, "/...")
	if trimmed == "..." || trimmed == "." || trimmed == "" {
		rel, err := toRepoRel(repoRoot, cwd, ".")
		if err != nil {
			return err
		}
		tf.treeDirs[rel] = true
		return nil
	}
	absDir := trimmed
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(cwd, trimmed)
	}
	if info, err := os.Stat(absDir); err == nil && info.IsDir() {
		rel, relErr := toRepoRel(repoRoot, cwd, trimmed)
		if relErr != nil {
			return relErr
		}
		tf.treeDirs[rel] = true
		return nil
	}
	*pkgPatterns = append(*pkgPatterns, raw)
	return nil
}

func isBuildExclusionError(errMsg string) bool {
	return strings.Contains(errMsg, "build constraints exclude all Go files") ||
		strings.Contains(errMsg, "no Go files")
}

func expandGoPackageDirs(ctx context.Context, tf *targetFilter, repoRoot, cwd string, patterns []string) error {
	args := make([]string, 0, len(patterns)+4)
	args = append(args, "list", "-e", "-f", "{{.Dir}}\t{{if .Error}}{{.Error.Err}}{{end}}")
	args = append(args, patterns...)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = cwd
	cmd.Env = cLocaleEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return fmt.Errorf("resolve targets %v: %w", patterns, err)
		}
		return fmt.Errorf("resolve targets %v: %s", patterns, msg)
	}
	stderrStr := strings.TrimSpace(stderr.String())
	if strings.Contains(stderrStr, "matched no packages") {
		return fmt.Errorf("resolve targets %v: %s", patterns, stderrStr)
	}

	resolvedCount := 0
	for line := range strings.SplitSeq(stdout.String(), "\n") {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		dir, errMsg, _ := strings.Cut(line, "\t")
		if errMsg != "" {
			if dir == "" || !isBuildExclusionError(errMsg) {
				return fmt.Errorf("resolve targets %v: %s", patterns, errMsg)
			}
		}
		if dir == "" {
			continue
		}
		rel, err := toRepoRel(repoRoot, cwd, dir)
		if err != nil {
			return err
		}
		tf.exactDirs[rel] = true
		resolvedCount++
	}
	if resolvedCount == 0 && len(tf.treeDirs) == 0 {
		return fmt.Errorf("resolve targets %v: no packages resolved", patterns)
	}
	return nil
}

func toRepoRel(repoRoot, cwd, p string) (string, error) {
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	rel, err := filepath.Rel(repoRoot, abs)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("path %q is outside repository root %q", p, repoRoot)
	}
	return rel, nil
}
