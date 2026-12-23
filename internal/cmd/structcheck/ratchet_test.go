//go:build !js

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type tempRepo struct {
	t    *testing.T
	dir  string
	base string
}

func newTempRepo(t *testing.T, initialFiles map[string]string) *tempRepo {
	t.Helper()
	dir := t.TempDir()
	r := &tempRepo{t: t, dir: dir}
	r.git("init", "-b", "main")
	r.git("config", "user.name", "Test User")
	r.git("config", "user.email", "test@example.com")
	if _, ok := initialFiles["go.mod"]; !ok {
		r.writeFile("go.mod", "module example.com/structchecktest\n\ngo 1.27.0\n")
	}
	for p, content := range initialFiles {
		r.writeFile(p, content)
	}
	r.git("add", "-A")
	r.git("commit", "-m", "initial commit")
	r.base = strings.TrimSpace(r.git("rev-parse", "HEAD"))
	return r
}

func (r *tempRepo) writeFile(relPath, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *tempRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", append([]string{"-C", r.dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func (r *tempRepo) commitAll(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-m", msg)
	return strings.TrimSpace(r.git("rev-parse", "HEAD"))
}

func (r *tempRepo) runCLI(args ...string) (int, string, string) {
	r.t.Helper()
	return r.runCLIInDir(r.dir, args...)
}

func (r *tempRepo) runCLIInDir(dir string, args ...string) (int, string, string) {
	r.t.Helper()
	r.t.Chdir(dir)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

const fiveLayerFunc = `package p
func deep5(a bool) {
	if a {
		if a {
			if a {
				if a {
					if a {
						_ = a
					}
				}
			}
		}
	}
}
`

const sixLayerFunc = `package p
func deep5(a bool) {
	if a {
		if a {
			if a {
				if a {
					if a {
						if a {
							_ = a
						}
					}
				}
			}
		}
	}
}
`

const fourLayerFunc = `package p
func deep5(a bool) {
	if a {
		if a {
			if a {
				if a {
					_ = a
				}
			}
		}
	}
}
`

func TestRatchetEndToEndScenarios(t *testing.T) {
	t.Run("no modified production files exits zero", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/base.go": fourLayerFunc,
		})
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("code = %d, stderr = %s", code, stderr)
		}
		if !strings.Contains(stdout, "no modified production Go files") {
			t.Fatalf("unexpected stdout:\n%s", stdout)
		}
	})

	t.Run("added function at depth 4 passes while depth 5 fails", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{"p/base.go": "package p\n"})
		repo.writeFile("p/good.go", fourLayerFunc)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "PASS") {
			t.Fatalf("depth 4 failed: code=%d stdout=\n%s", code, stdout)
		}

		repo.writeFile("p/bad.go", fiveLayerFunc)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "FAIL (depth >= 5)") {
			t.Fatalf("depth 5 should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("existing depth 5 unchanged and improved pass while worsened fails", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy.go": fiveLayerFunc + "\nfunc helper(x int) int { return x }\n",
		})
		repo.writeFile("p/legacy.go", fiveLayerFunc+"\nfunc helper(x int) int { return x + 1 }\n")
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("unchanged legacy deep func should pass: code=%d stdout=\n%s", code, stdout)
		}

		// Touching deep5 itself without increasing maxDepth stays ratcheted and passes.
		repo.writeFile("p/legacy.go", strings.Replace(fiveLayerFunc, "_ = a", "_ = !a", 1))
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "PASS (ratchet: unchanged)") {
			t.Fatalf("ratchet unchanged should pass: code=%d stdout=\n%s", code, stdout)
		}

		// Improving 5 -> 4 passes.
		repo.writeFile("p/legacy.go", fourLayerFunc)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "PASS (improved)") {
			t.Fatalf("improved 5->4 should pass: code=%d stdout=\n%s", code, stdout)
		}

		// Worsening 5 -> 6 fails.
		repo.writeFile("p/legacy.go", sixLayerFunc)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "FAIL (depth increased >= 5)") {
			t.Fatalf("worsened 5->6 should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("existing depth 6 improved to 5 passes via ratchet", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{"p/legacy.go": sixLayerFunc})
		repo.writeFile("p/legacy.go", fiveLayerFunc)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "PASS (ratchet: improved)") {
			t.Fatalf("improved 6->5 should pass: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("closure worsening caught even when host function stays at depth 5", func(t *testing.T) {
		base := fiveLayerFunc + `
func hostWithClosures(a, b bool) {
	unchanged := func() {
		if a {
			if a {
				if a {
					if a {
						if a {
							_ = a
						}
					}
				}
			}
		}
	}
	target := func() {
		if a {
			if b {
				_ = b
			}
		}
	}
	_, _ = unchanged, target
}
`
		repo := newTempRepo(t, map[string]string{"p/closures.go": base})

		// Inserting a sibling flat closure before unchanged must not confuse unchanged.
		withSibling := strings.Replace(base, "unchanged := func()", "flat := func() { _ = a }\n\t_ = flat\n\tunchanged := func()", 1)
		repo.writeFile("p/closures.go", withSibling)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("inserting flat sibling closure should pass: code=%d stdout=\n%s", code, stdout)
		}

		// Deepening target closure from 2 -> 5 must fail.
		deepTarget := strings.Replace(base, `if a {
			if b {
				_ = b
			}
		}`, `if a {
			if b {
				if a {
					if b {
						if a {
							_ = b
						}
					}
				}
			}
		}`, 1)
		repo.writeFile("p/closures.go", deepTarget)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "hostWithClosures$func2") {
			t.Fatalf("deepened closure should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("unrelated deep replacement closure fails as added", func(t *testing.T) {
		base := `package p
func host(alpha, beta, gamma bool) {
	oldClosure := func() {
		if alpha {
			if beta {
				if gamma {
					if alpha {
						if beta {
							_ = gamma
						}
					}
				}
			}
		}
	}
	_ = oldClosure
}
`
		repo := newTempRepo(t, map[string]string{"p/closures.go": base})

		// A slightly modified deep closure keeps high token similarity and passes via ratchet.
		modified := strings.Replace(base, "_ = gamma", "_ = alpha", 1)
		repo.writeFile("p/closures.go", modified)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "MODIFIED") || !strings.Contains(stdout, "PASS (ratchet:") {
			t.Fatalf("slightly modified deep closure should pass via MODIFIED ratchet: code=%d stdout=\n%s", code, stdout)
		}

		// Replacing it with a disjoint 0-similarity deep closure must fail as ADDED.
		replaced := `package p
func host(alpha, beta, gamma bool) {
	newClosure := func(px, py, pz, pw, pq int) {
		for k1 := range px {
			for k2 := range py {
				for k3 := range pz {
					for k4 := range pw {
						for k5 := range pq {
							println(k1, k2, k3, k4, k5)
						}
					}
				}
			}
		}
	}
	newClosure(1, 2, 3, 4, 5)
}
`
		repo.writeFile("p/closures.go", replaced)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "ADDED") || !strings.Contains(stdout, "FAIL (") {
			t.Fatalf("unrelated replacement closure should fail as ADDED: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("test files and generated files are skipped", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{"p/base.go": "package p\n"})
		repo.writeFile("p/deep_test.go", strings.Replace(sixLayerFunc, "package p", "package p\nimport \"testing\"\nfunc TestX(t *testing.T) {}", 1))
		repo.writeFile("p/gen.go", "// Code generated by gen. DO NOT EDIT.\n"+sixLayerFunc)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("test and generated files should be skipped: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("repeated compound guards ratchet", func(t *testing.T) {
		twoGuards := `package p
func g(a, b, c bool) {
	if a && b && c {
		_ = 1
	}
	if (a && b) && c {
		_ = 2
	}
}
`
		threeGuards := `package p
func g(a, b, c bool) {
	if a && b && c {
		_ = 1
	}
	if (a && b) && c {
		_ = 2
	}
	if a && (b && c) {
		_ = 3
	}
}
`
		fourGuards := threeGuards + `
func h(a, b, c bool) {
	if a && b && c {
		_ = 4
	}
}
`
		repo := newTempRepo(t, map[string]string{
			"p/two.go":   twoGuards,
			"p/three.go": threeGuards,
			"p/four.go":  fourGuards,
		})

		// Touching three.go elsewhere while keeping 3 guards passes via ratchet.
		repo.writeFile("p/three.go", threeGuards+"\nfunc other() {}\n")
		// Reducing four.go from 4 -> 3 passes via ratchet.
		repo.writeFile("p/four.go", threeGuards)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "PASS (ratchet: pre-existing/improved)") {
			t.Fatalf("unchanged/reduced guards should pass: code=%d stdout=\n%s", code, stdout)
		}

		// Expanding two.go from 2 -> 3 fails.
		repo.writeFile("p/two.go", threeGuards)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "FAIL (>= 3 occurrences, increased)") {
			t.Fatalf("expanding 2->3 guards should fail: code=%d stdout=\n%s", code, stdout)
		}

		// Reset two.go, add new file with 3 guards -> fails.
		repo.writeFile("p/two.go", twoGuards)
		repo.writeFile("p/new.go", threeGuards)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "p/new.go") {
			t.Fatalf("new file with 3 guards should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("rename preserves pre-existing depth ratchet and handles spaces in path", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/old name.go": fiveLayerFunc,
		})
		repo.git("mv", "p/old name.go", "p/new name.go")
		repo.writeFile("p/new name.go", strings.Replace(fiveLayerFunc, "_ = a", "_ = !a", 1))
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "MODIFIED") || !strings.Contains(stdout, "PASS (ratchet: unchanged)") {
			t.Fatalf("renamed file with pre-existing depth 5 should pass: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("base-rev accepts split-commit baseline and rejects mutually exclusive flags", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{"p/a.go": "package p\n"})
		repo.writeFile("p/a.go", fourLayerFunc)
		c1 := repo.commitAll("commit 1")
		repo.writeFile("p/b.go", fourLayerFunc)
		repo.commitAll("commit 2")

		code, stdout, stderr := repo.runCLI("--base-rev", c1)
		if code != 0 || !strings.Contains(stdout, "p/b.go") || strings.Contains(stdout, "p/a.go") {
			t.Fatalf("base-rev should inspect only commit 2: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}

		code, _, stderr = repo.runCLI("--base", "main", "--base-rev", c1)
		if code != 2 || !strings.Contains(stderr, "mutually exclusive") {
			t.Fatalf("mutually exclusive flags should exit 2: code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("explicit target paths scope analysis", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"pkga/a.go": "package pkga\n",
			"pkgb/b.go": "package pkgb\n",
		})
		repo.writeFile("pkga/a.go", fiveLayerFunc)
		repo.writeFile("pkgb/b.go", fourLayerFunc)

		// Filtering to ./pkgb ignores pkga failure.
		code, stdout, stderr := repo.runCLI("--base", "main", "./pkgb")
		if code != 0 || !strings.Contains(stdout, "pkgb/b.go") || strings.Contains(stdout, "pkga/a.go") {
			t.Fatalf("target ./pkgb should pass: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}

		// Go import path and wildcard ./... pattern exercise package resolution.
		code, stdout, stderr = repo.runCLI("--base", "main", "example.com/structchecktest/pkgb")
		if code != 0 || !strings.Contains(stdout, "pkgb/b.go") || strings.Contains(stdout, "pkga/a.go") {
			t.Fatalf("target import path should pass: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
		code, stdout, _ = repo.runCLI("--base", "main", "./pkga/...")
		if code != 1 || !strings.Contains(stdout, "pkga/a.go") {
			t.Fatalf("target ./pkga/... should fail: code=%d stdout=\n%s", code, stdout)
		}

		// Filtering to pkga/a.go reports failure.
		code, stdout, _ = repo.runCLI("--base", "main", "pkga/a.go")
		if code != 1 || !strings.Contains(stdout, "pkga/a.go") {
			t.Fatalf("target pkga/a.go should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("added function containing deep closure fails", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{"p/base.go": "package p\n"})
		repo.writeFile("p/closure_new.go", `package p
func newHost(a bool) {
	fn := func() {
		if a {
			if a {
				if a {
					if a {
						if a {
							_ = a
						}
					}
				}
			}
		}
	}
	_ = fn
}
`)
		code, stdout, _ := repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "newHost$func1") || !strings.Contains(stdout, "FAIL (closure depth >= 5)") {
			t.Fatalf("added function with depth-5 closure should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("package var closure worsening and cross-OS build-tagged files are enforced", func(t *testing.T) {
		baseVar := `package p
var handler = func(a, b bool) {
	if a {
		if b {
			_ = a
		}
	}
}
`
		repo := newTempRepo(t, map[string]string{
			"p/var.go": baseVar,
		})

		// Two occurrences of 3-atom guard produce NOTE without failing.
		twoNote := `package p
func noteFunc(a, b, c bool) {
	if a && b && c {
		_ = 1
	}
	if (a && b) && c {
		_ = 2
	}
}
`
		repo.writeFile("p/note.go", twoNote)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 || !strings.Contains(stdout, "NOTE (2 occurrences)") {
			t.Fatalf("2 guard occurrences should emit NOTE and pass: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}

		// Cross-OS build-tagged production file must still be checked by AST tool.
		repo.writeFile("p/win_only.go", "//go:build windows\n\n"+fiveLayerFunc)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "p/win_only.go") {
			t.Fatalf("windows-tagged deep file should fail: code=%d stdout=\n%s", code, stdout)
		}

		// Remove cross-OS failure and worsen package var closure 2 -> 5.
		repo.writeFile("p/win_only.go", "//go:build windows\n\npackage p\n")
		repo.writeFile("p/var.go", strings.Replace(baseVar, `if a {
		if b {
			_ = a
		}
	}`, `if a {
		if b {
			if a {
				if b {
					if a {
						_ = a
					}
				}
			}
		}
	}`, 1))
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "var:handler$func1") {
			t.Fatalf("worsened package var closure should fail: code=%d stdout=\n%s", code, stdout)
		}
	})

	t.Run("target filtering respects subdir cwd and rejects invalid targets", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"pkga/a.go": "package pkga\n",
			"pkgb/b.go": "package pkgb\n",
			"winonly/w.go": `//go:build windows

package winonly
`,
		})
		repo.writeFile("pkga/a.go", fiveLayerFunc)
		repo.writeFile("pkgb/b.go", fourLayerFunc)
		repo.writeFile("winonly/w.go", "//go:build windows\n\n"+fiveLayerFunc)

		// Running ./... from pkgb must not include pkga or winonly.
		code, stdout, stderr := repo.runCLIInDir(filepath.Join(repo.dir, "pkgb"), "--base", "main", "./...")
		if code != 0 || !strings.Contains(stdout, "pkgb/b.go") || strings.Contains(stdout, "pkga/a.go") {
			t.Fatalf("./... from subdir pkgb should scope to pkgb: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}

		// Cross-OS build-excluded package passed explicitly must still run AST audit,
		// both as a package directory and as a recursive ./... tree pattern.
		for _, winTarget := range []string{"./winonly", "./winonly/..."} {
			code, stdout, stderr = repo.runCLI("--base", "main", winTarget)
			if code != 1 || !strings.Contains(stdout, "winonly/w.go") {
				t.Fatalf("explicit %s should fail on depth 5: code=%d stderr=%s stdout=\n%s", winTarget, code, stderr, stdout)
			}
		}

		// Empty --base / --base-rev values must fail with exit code 2.
		for _, badArgs := range [][]string{{"--base", ""}, {"--base-rev", ""}} {
			code, _, stderr = repo.runCLI(badArgs...)
			if code != 2 || !strings.Contains(stderr, "must not be empty") {
				t.Fatalf("empty flag %v should exit 2: code=%d stderr=%s", badArgs, code, stderr)
			}
		}
		code, _, stderr = repo.runCLI("--base", "main", "--base-rev", "")
		if code != 2 || !strings.Contains(stderr, "mutually exclusive") {
			t.Fatalf("--base with empty --base-rev should still report mutual exclusion: code=%d stderr=%s", code, stderr)
		}

		// Invalid package patterns or missing paths must return non-zero error.
		for _, badTarget := range []string{"./no_such_pkg", "./no_such_pkg/...", "example.com/structchecktest/missing"} {
			code, _, stderr = repo.runCLI("--base", "main", badTarget)
			if code == 0 || !strings.Contains(stderr, "resolve targets") {
				t.Fatalf("invalid target %q should fail with error, got code=%d stderr=%s", badTarget, code, stderr)
			}
		}
	})

	t.Run("var group reordering does not trigger false added failure", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/vars.go": `package p
var (
	alpha = 1
	deepHandler = func(a, b, c, d, e bool) {
		if a {
			if b {
				if c {
					if d {
						if e {
							_ = e
						}
					}
				}
			}
		}
	}
)
`,
		})
		repo.writeFile("p/vars.go", `package p
var (
	inserted = 2
	deepHandler = func(a, b, c, d, e bool) {
		if a {
			if b {
				if c {
					if d {
						if e {
							_ = e
						}
					}
				}
			}
		}
	}
)
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("reordering unrelated var specs must pass: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("prepended trivial closure does not steal pre-existing deep closure baseline", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/host.go": `package p
func host(a, b, c, d, e bool, xs []int) {
	run := func() {
		if len(xs) > 0 {
			if a {
				if b {
					if c {
						if d {
							_ = e
						}
					}
				}
			}
		}
	}
	run()
}
`,
		})
		repo.writeFile("p/host.go", `package p
func host(a, b, c, d, e bool, xs []int) {
	defer func() { _ = a }()
	run := func() {
		if len(xs) > 1 {
			if a {
				if b {
					if c {
						if d {
							_ = e
						}
					}
				}
			}
		}
	}
	run()
}
`)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 || strings.Contains(stdout, "host$func1") || !strings.Contains(stdout, "host$func2") {
			t.Fatalf("trivial prepended closure should be filtered and deep closure ratcheted: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}
	})

	t.Run("renamed test file, ungenerated file, and testdata dir handling", func(t *testing.T) {
		repo := newTempRepo(t, map[string]string{
			"p/legacy_test.go": fiveLayerFunc,
			"p/gen.go":         "// Code generated by gen. DO NOT EDIT.\n" + fiveLayerFunc,
			"testdata/ok.go":   "package testdata\n",
		})

		// testdata production-named Go files are ignored.
		repo.writeFile("testdata/deep.go", sixLayerFunc)
		repo.writeFile("p/testdata/deep.go", sixLayerFunc)
		code, stdout, stderr := repo.runCLI("--base", "main")
		if code != 0 {
			t.Fatalf("testdata files should be skipped: code=%d stderr=%s stdout=\n%s", code, stderr, stdout)
		}

		// Removing generated header converts file into hand-written production code and fails.
		repo.writeFile("p/gen.go", fiveLayerFunc)
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "p/gen.go") || !strings.Contains(stdout, "ADDED") {
			t.Fatalf("ungenerated file should fail as ADDED: code=%d stdout=\n%s", code, stdout)
		}

		// Restore gen.go, rename _test.go into production .go -> must NOT inherit test exemption.
		repo.writeFile("p/gen.go", "// Code generated by gen. DO NOT EDIT.\n"+fiveLayerFunc)
		repo.git("mv", "p/legacy_test.go", "p/legacy_prod.go")
		code, stdout, _ = repo.runCLI("--base", "main")
		if code != 1 || !strings.Contains(stdout, "p/legacy_prod.go") || !strings.Contains(stdout, "ADDED") {
			t.Fatalf("renamed test->prod file should fail as ADDED: code=%d stdout=\n%s", code, stdout)
		}
	})
}
