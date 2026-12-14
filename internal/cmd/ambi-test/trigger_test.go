package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"testing"
)

func TestChangedFilesPreservesGitPaths(t *testing.T) {
	repo := initBenchTestGitRepo(t)
	const tracked = "pkg/并发.go"
	const untracked = "internal/platform/darwin/窗口 +[1].go"
	want := []string{tracked, untracked}
	if runtime.GOOS != "windows" {
		want = append(want, "docs/\"quoted\"\tline\nbreak\r")
	}
	for _, rel := range want {
		p := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "package pkg\n"
		if rel == tracked {
			body += "var c chan int\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"config", "core.quotePath", "true"}, {"add", tracked}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	slices.Sort(want)
	got, err := ChangedFiles(repo, "HEAD")
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ChangedFiles = %q, %v, want %q", got, err, want)
	}
	if ok, why := EvalConcurrency(true, got, nil, regexp.MustCompile(DefaultRacePattern),
		func(f string) ([]byte, error) { return readRepoFile(repo, f) },
		func(f string) ([]byte, error) { return readGitShowFile(repo, "HEAD", f) }); !ok || why != tracked+" uses concurrency" {
		t.Errorf("race trigger = %v, %q", ok, why)
	}
	plan, err := EvalGUI(true, got, "darwin", DefaultGUIPaths, map[string][]string{"darwin": DefaultGUIPathsDarwin})
	if err != nil || !plan.RunLocal || len(plan.Hits) != 1 || plan.Hits[0].Reason != untracked {
		t.Errorf("GUI trigger = %+v, %v", plan, err)
	}
	if why, hit, err := EvalDepsOf(repo, "pkg", true, got); err != nil || !hit || why != tracked {
		t.Errorf("bench trigger = %q, %v, %v", why, hit, err)
	}
}
