package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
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

func TestEvalConcurrencyASTAndSamePackageSymbols(t *testing.T) {
	writeFile := func(t *testing.T, repo, rel, content string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGit := func(t *testing.T, repo string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	newRepo := func(t *testing.T, baseFiles map[string]string) string {
		t.Helper()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		for rel, content := range baseFiles {
			writeFile(t, repo, rel, content)
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-q", "-m", "base")
		return repo
	}

	t.Run("ignores comments strings and production Parallel", func(t *testing.T) {
		repo := newRepo(t, map[string]string{
			"pkg/vec.go": "package pkg\ntype Vec struct{}\nfunc (Vec) Parallel() {}\n",
		})
		writeFile(t, repo, "pkg/use.go", `package pkg
// go func() {}
// sync.Mutex <-ch
const doc = "atomic.Int64 t.Parallel() time.AfterFunc()"
func f(v Vec) { v.Parallel() }
`)
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"pkg/use.go"}, nil, defaultRaceRegex)
		if got {
			t.Fatalf("expected no concurrency trigger, got (%v, %q)", got, why)
		}
	})

	t.Run("detects test Parallel and RunParallel", func(t *testing.T) {
		repo := newRepo(t, map[string]string{"pkg/base.go": "package pkg\n"})
		writeFile(t, repo, "pkg/a_test.go", "package pkg\nimport \"testing\"\nfunc TestP(t *testing.T) { t.Parallel() }\n")
		writeFile(t, repo, "pkg/b_test.go", "package pkg\nimport \"testing\"\nfunc BenchmarkP(b *testing.B) { b.RunParallel(func(pb *testing.PB) {}) }\n")
		writeFile(t, repo, "pkg/c_test.go", "package pkg\ntype X struct{}\nfunc (X) Parallel(int) {}\nfunc (X) RunParallel() {}\nfunc TestNo(t *testing.T) { var x X; x.Parallel(1); x.RunParallel() }\n")
		for _, tc := range []struct {
			file string
			want bool
		}{
			{"pkg/a_test.go", true},
			{"pkg/b_test.go", true},
			{"pkg/c_test.go", false},
		} {
			got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{tc.file}, nil, nil)
			if got != tc.want {
				t.Errorf("%s: got (%v, %q), want %v", tc.file, got, why, tc.want)
			}
		}
	})

	t.Run("detects cross-file sync and atomic symbols", func(t *testing.T) {
		repo := newRepo(t, map[string]string{
			"pkg/defs.go": `package pkg
import (
	s "sync"
	a "sync/atomic"
)
type Holder struct {
	slots []a.Int64
	flag  *a.Bool
	ptr   a.Pointer[int]
	s.Mutex
}
var scratches = s.Pool{}
var ptrPool = &s.Pool{}
var cond = s.NewCond(new(s.Mutex))
var boxed = new(a.Uint64)
var globalFlag a.Bool
`,
		})
		for name, src := range map[string]string{
			"index_recv":   "package pkg\nfunc f(h *Holder, i int) { h.slots[i].Store(1) }\n",
			"paren_deref":  "package pkg\nfunc f(h *Holder) { (*h.flag).Store(true) }\n",
			"generic_ptr":  "package pkg\nfunc f(h *Holder) { _ = h.ptr.Load() }\n",
			"embed_lock":   "package pkg\nfunc f(h *Holder) { h.Lock(); h.Unlock() }\n",
			"var_pool":     "package pkg\nfunc f() { _ = scratches.Get() }\n",
			"var_ptr_pool": "package pkg\nfunc f() { ptrPool.Put(nil) }\n",
			"var_newcond":  "package pkg\nfunc f() { cond.Broadcast() }\n",
			"var_new_atom": "package pkg\nfunc f() { _ = boxed.Load() }\n",
			"var_explicit": "package pkg\nfunc f() { globalFlag.Store(true) }\n",
		} {
			file := "pkg/use_" + name + ".go"
			writeFile(t, repo, file, src)
			got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{file}, nil, defaultRaceRegex)
			if !got {
				t.Errorf("%s: expected concurrency trigger, got (%v, %q)", name, got, why)
			}
		}
	})

	t.Run("detects time.AfterFunc runtime.LockOSThread and generic go call", func(t *testing.T) {
		repo := newRepo(t, map[string]string{"pkg/base.go": "package pkg\n"})
		for name, src := range map[string]string{
			"after_func": "package pkg\nimport tm \"time\"\nfunc f() { tm.AfterFunc(0, func() {}) }\n",
			"lock_os":    "package pkg\nimport rt \"runtime\"\nfunc f() { rt.LockOSThread() }\n",
			"unlock_os":  "package pkg\nimport \"runtime\"\nfunc f() { runtime.UnlockOSThread() }\n",
			"generic_go": "package pkg\nfunc run[T any](v T) {}\nfunc f() { go run[int](1) }\n",
			"cas_call":   "package pkg\nfunc f(x interface{ CompareAndSwapUint32(uint32, uint32) bool }) { x.CompareAndSwapUint32(0, 1) }\n",
		} {
			file := "pkg/" + name + ".go"
			writeFile(t, repo, file, src)
			got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{file}, nil, nil)
			if !got {
				t.Errorf("%s: expected concurrency trigger, got (%v, %q)", name, got, why)
			}
		}
	})

	t.Run("deleted subdir definition and caller still trigger from mergeBase", func(t *testing.T) {
		repo := newRepo(t, map[string]string{
			"internal/sub/defs.go":         "package sub\nimport \"sync/atomic\"\ntype State struct { count atomic.Int64 }\n",
			"internal/sub/use.go":          "package sub\nfunc bump(s *State) { s.count.Add(1) }\n",
			"internal/sub/\u4e2d\u6587.go": "package sub\nfunc noop() {}\n",
		})
		for _, rel := range []string{"internal/sub/defs.go", "internal/sub/use.go"} {
			runGit(t, repo, "rm", "-q", rel)
		}
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"internal/sub/use.go"}, nil, defaultRaceRegex)
		if !got || !strings.Contains(why, "used concurrency") {
			t.Fatalf("expected base subdir concurrency trigger, got (%v, %q)", got, why)
		}
	})

	t.Run("deleted root definition and caller still trigger from mergeBase", func(t *testing.T) {
		repo := newRepo(t, map[string]string{
			"defs.go": "package root\nimport \"sync/atomic\"\nvar rootCount atomic.Int64\n",
			"use.go":  "package root\nfunc bump() { rootCount.Add(1) }\n",
		})
		for _, rel := range []string{"defs.go", "use.go"} {
			runGit(t, repo, "rm", "-q", rel)
		}
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"use.go"}, nil, defaultRaceRegex)
		if !got || !strings.Contains(why, "used concurrency") {
			t.Fatalf("expected base root concurrency trigger, got (%v, %q)", got, why)
		}
	})

	t.Run("non-test file ignores test-only sync symbols in same package", func(t *testing.T) {
		repo := newRepo(t, map[string]string{
			"pkg/helper_test.go": "package pkg\nimport \"sync/atomic\"\nvar testOnly struct { slot atomic.Int64 }\n",
		})
		writeFile(t, repo, "pkg/prod.go", "package pkg\ntype plain struct{}\nfunc (plain) Store(int) {}\ntype bag struct { slot plain }\nfunc f(b bag) { b.slot.Store(1) }\n")
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"pkg/prod.go"}, nil, defaultRaceRegex)
		if got {
			t.Fatalf("prod file must not be polluted by _test.go symbols, got (%v, %q)", got, why)
		}
		writeFile(t, repo, "pkg/caller_test.go", "package pkg\nfunc f() { testOnly.slot.Store(1) }\n")
		got, why = EvalConcurrencyInRepo(repo, "HEAD", true, []string{"pkg/caller_test.go"}, nil, defaultRaceRegex)
		if !got {
			t.Fatalf("test file should see same-package _test.go sync symbols, got (%v, %q)", got, why)
		}
	})

	t.Run("malformed go falls back to regex even with nil pattern", func(t *testing.T) {
		repo := newRepo(t, map[string]string{"pkg/base.go": "package pkg\n"})
		writeFile(t, repo, "pkg/broken.go", "package pkg\nfunc ( { time.AfterFunc(0, f)\n")
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"pkg/broken.go"}, nil, nil)
		if !got {
			t.Fatalf("malformed go fallback failed with nil pattern: (%v, %q)", got, why)
		}
	})

	t.Run("custom race pattern ORs with AST", func(t *testing.T) {
		repo := newRepo(t, map[string]string{"pkg/base.go": "package pkg\n"})
		writeFile(t, repo, "pkg/custom.go", "package pkg\n// CUSTOM_ASYNC_TOKEN\nfunc f() {}\n")
		custom := regexp.MustCompile(`CUSTOM_ASYNC_TOKEN`)
		got, why := EvalConcurrencyInRepo(repo, "HEAD", true, []string{"pkg/custom.go"}, nil, custom)
		if !got || !strings.Contains(why, "uses concurrency") {
			t.Fatalf("custom pattern should trigger via ast || matchLines, got (%v, %q)", got, why)
		}
	})
}
