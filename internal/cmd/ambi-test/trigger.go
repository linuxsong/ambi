package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// EvalConcurrency mirrors D2082's race-if-touched rule: returns true and the
// reason when there is no merge base, when a changed file starts with any
// prefix in paths, or when a changed Go file matches pattern in either the
// working tree or the merge base.
func EvalConcurrency(
	hasBase bool,
	changed []string,
	paths []string,
	pattern *regexp.Regexp,
	readWorkFile func(string) ([]byte, error),
	readBaseFile func(string) ([]byte, error),
) (bool, string) {
	if !hasBase {
		return true, "no base revision to compare with"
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
		if data, err := readWorkFile(f); err == nil && matchLines(pattern, data) {
			return true, fmt.Sprintf("%s uses concurrency", f)
		}
		if data, err := readBaseFile(f); err == nil && matchLines(pattern, data) {
			return true, fmt.Sprintf("%s used concurrency", f)
		}
	}
	return false, ""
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
