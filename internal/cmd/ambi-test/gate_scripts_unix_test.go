//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Run the real gate with a stub go driver, without building or opening windows.
func runGateScript(t *testing.T, dir, script string, want int, env ...string) {
	t.Helper()
	scriptPath := script
	if !filepath.IsAbs(scriptPath) {
		scriptPath = filepath.Join("..", "..", "..", "scripts", script)
	}
	cmd := exec.CommandContext(t.Context(), "bash", scriptPath)
	cmd.Env = append([]string{"PATH=" + dir + ":" + os.Getenv("PATH"), "TMPDIR=" + dir}, env...)
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
		t.Fatalf("%s: %v, want exit %d\n%s", script, err, want, out)
	}
}

func TestVerifyNotifyScript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeScript(t, dir, "go", `if [ "$2" = "-json" ]; then
  printf '%s' "$EVENTS"
  exit "$DRIVER"
fi
`)
	known := filepath.Join(dir, "known")
	if err := os.WriteFile(known, []byte("TestKnown\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptSrc, err := os.ReadFile(filepath.Join("..", "..", "..", "scripts", "verify-notify.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Fixture repository with ./ui present exercises the full JSON validation logic.
	repoWithUI := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoWithUI, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoWithUI, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoWithUI, "scripts", "verify-notify.sh"), scriptSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fixture repository without ./ui, ./examples, or ./internal/loads skips cleanly.
	repoEmpty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoEmpty, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoEmpty, "scripts", "verify-notify.sh"), scriptSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	const passed = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestOK"}
{"Action":"pass","Package":"github.com/linuxsong/ambi/ui","Test":"TestOK"}
`
	const failed = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestKnown"}
{"Action":"fail","Package":"github.com/linuxsong/ambi/ui","Test":"TestKnown"}
`
	const running = `{"Action":"run","Package":"github.com/linuxsong/ambi/ui","Test":"TestMore"}
`
	const skipped = `{"Action":"skip","Package":"github.com/linuxsong/ambi/ui","Test":"TestMore"}
`
	const panicLine = `{"Action":"output","Package":"github.com/linuxsong/ambi/ui","Output":"panic: unexpected\n"}
`
	const pkgFail = `{"Action":"fail","Package":"github.com/linuxsong/ambi/ui"}`
	const pkgPass = `{"Action":"pass","Package":"github.com/linuxsong/ambi/ui"}`
	for _, tc := range []struct {
		name, events, known string
		driver, want        int
	}{
		{"expected failure", passed + failed + running + skipped + pkgFail, known, 1, 0},
		{"empty list", passed + pkgPass, os.DevNull, 0, 0},
		{"driver crash", passed + failed + pkgFail, known, 2, 1},
		{"driver mismatch", passed + failed + pkgFail, known, 0, 1},
		{"missing package result", passed + failed, known, 1, 1},
		{"package mismatch", passed + failed + pkgPass, known, 1, 1},
		{"unfinished test", passed + failed + running + pkgFail, known, 1, 1},
		{"panic", passed + failed + panicLine + pkgFail, known, 1, 1},
		{"no passes", failed + pkgFail, known, 1, 1},
		{"stale list", passed + pkgPass, known, 0, 1},
		{"new failure", passed + failed + pkgFail, os.DevNull, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repoWithUI, "scripts", "verify-notify.sh"))
			cmd.Env = []string{
				"PATH=" + dir + ":" + os.Getenv("PATH"),
				"TMPDIR=" + dir,
				"_AMBI_TEST_ENV_READY=1",
				"AMBI_TEST_NOTIFY_SKIP=",
				"AMBI_TEST_NOTIFY_KNOWN=" + tc.known,
				"EVENTS=" + tc.events,
				"DRIVER=" + strconv.Itoa(tc.driver),
			}
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.want {
				t.Fatalf("verify-notify.sh: %v, want exit %d\n%s", err, tc.want, out)
			}
		})
	}
	t.Run("missing ui skips cleanly", func(t *testing.T) {
		cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repoEmpty, "scripts", "verify-notify.sh"))
		cmd.Env = []string{
			"PATH=" + dir + ":" + os.Getenv("PATH"),
			"TMPDIR=" + dir,
			"_AMBI_TEST_ENV_READY=1",
			"AMBI_TEST_NOTIFY_SKIP=",
			"AMBI_TEST_NOTIFY_KNOWN=" + known,
		}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "./ui not present, skipped") {
			t.Fatalf("missing ui verify-notify: err=%v out=%s", err, out)
		}
	})
}

func TestX11OnlyWMMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	goLog := filepath.Join(dir, "go.log")
	xorgLog := filepath.Join(dir, "xorg.log")
	writeScript(t, dir, "Xorg", `echo started >>"`+xorgLog+`"; sleep 10`)
	writeScript(t, dir, "xauth", `exit 0`)
	writeScript(t, dir, "xdpyinfo", `exit 0`)
	writeScript(t, dir, "openbox", `if [ "${1:-}" = "--version" ]; then echo "Openbox mock"; exit 0; fi; sleep 10`)
	writeScript(t, dir, "xprop", `echo "_NET_SUPPORTING_WM_CHECK(WINDOW): window id # 0x1234"`)
	writeScript(t, dir, "go", `printf '%s\n' "$*" >>"`+goLog+`"
printf '%s' "$MOCK_WM_OUT"
exit "${MOCK_WM_RC:-0}"
`)
	runX11WithBash := func(bashBin string, extraEnv ...string) (int, string) {
		_ = os.Remove(goLog)
		_ = os.Remove(xorgLog)
		cmd := exec.CommandContext(t.Context(), bashBin, filepath.Join("..", "..", "..", "scripts", "linux", "x11-test.sh"))
		cmd.Env = append([]string{"PATH=" + dir + ":" + os.Getenv("PATH"), "TMPDIR=" + dir}, extraEnv...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("x11-test.sh failed to start: %v", err)
			}
			return cmd.ProcessState.ExitCode(), string(out)
		}
		return 0, string(out)
	}
	runX11 := func(extraEnv ...string) (int, string) {
		return runX11WithBash("bash", extraEnv...)
	}

	// 1. Conflict with AMBI_X11_OPENBOX=0 exits 2 before starting Xorg.
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "AMBI_X11_OPENBOX=0"); rc != 2 || !strings.Contains(out, "conflicts with AMBI_X11_OPENBOX=0") {
		t.Fatalf("ONLY_WM+OPENBOX=0 rc=%d want 2:\n%s", rc, out)
	}
	if _, err := os.Stat(xorgLog); err == nil {
		t.Fatal("Xorg should not start when ONLY_WM conflicts with OPENBOX=0")
	}

	// 2. Conflict with AMBI_X11_PKGS exits 1 before starting Xorg.
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "AMBI_X11_PKGS=./e2e"); rc != 1 || !strings.Contains(out, "conflicts with AMBI_X11_PKGS") {
		t.Fatalf("ONLY_WM+PKGS rc=%d want 1:\n%s", rc, out)
	}
	if _, err := os.Stat(xorgLog); err == nil {
		t.Fatal("Xorg should not start when ONLY_WM conflicts with AMBI_X11_PKGS")
	}

	// 3. Normal ONLY_WM skips pass 1 and passes with both WM PASS lines and zero SKIPs.
	const bothPass = "=== RUN   TestX11TitleBarWithWM\n--- PASS: TestX11TitleBarWithWM (0.01s)\n=== RUN   TestX11GeometryWithWM\n--- PASS: TestX11GeometryWithWM (0.01s)\nPASS\n"
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "MOCK_WM_OUT="+bothPass); rc != 0 {
		t.Fatalf("ONLY_WM pass rc=%d want 0:\n%s", rc, out)
	}
	calls, err := os.ReadFile(goLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "^TestX11(TitleBar|Geometry)WithWM$") {
		t.Fatalf("expected exactly 1 WM go test call, got: %q", lines)
	}

	// 4. Missing one WM PASS or containing top-level/deeply-nested SKIP fails closed.
	const oneSkip = "=== RUN   TestX11TitleBarWithWM\n--- PASS: TestX11TitleBarWithWM (0.01s)\n=== RUN   TestX11GeometryWithWM\n--- SKIP: TestX11GeometryWithWM (0.00s)\nPASS\n"
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "MOCK_WM_OUT="+oneSkip); rc != 1 || !strings.Contains(out, "WM test skipped") {
		t.Fatalf("ONLY_WM skip rc=%d want 1:\n%s", rc, out)
	}
	const deepSkip = "=== RUN   TestX11TitleBarWithWM\n--- PASS: TestX11TitleBarWithWM (0.01s)\n=== RUN   TestX11GeometryWithWM\n        --- SKIP: TestX11GeometryWithWM/outer/leaf (0.00s)\n--- PASS: TestX11GeometryWithWM (0.01s)\nPASS\n"
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "MOCK_WM_OUT="+deepSkip); rc != 1 || !strings.Contains(out, "WM test skipped") {
		t.Fatalf("ONLY_WM deep nested skip rc=%d want 1:\n%s", rc, out)
	}
	const onlyOnePass = "=== RUN   TestX11TitleBarWithWM\n--- PASS: TestX11TitleBarWithWM (0.01s)\nPASS\n"
	if rc, out := runX11("AMBI_X11_ONLY_WM=1", "MOCK_WM_OUT="+onlyOnePass); rc != 1 || !strings.Contains(out, "did not report PASS") {
		t.Fatalf("ONLY_WM missing second pass rc=%d want 1:\n%s", rc, out)
	}

	// 5. Verify empty tags array under /bin/bash (bash 3.2 on macOS) + set -u does not fail unbound.
	if _, err := os.Stat("/bin/bash"); err == nil {
		if rc, out := runX11WithBash("/bin/bash", "AMBI_X11_ONLY_WM=1", "MOCK_WM_OUT="+bothPass); rc != 0 {
			t.Fatalf("/bin/bash ONLY_WM empty tags rc=%d want 0:\n%s", rc, out)
		}
		if rc, out := runX11WithBash("/bin/bash", "AMBI_X11_OPENBOX=0", "MOCK_WM_OUT=ok\n"); rc != 0 {
			t.Fatalf("/bin/bash pass1 empty tags rc=%d want 0:\n%s", rc, out)
		}
	}
}

func TestContainerTestX11WMOnlyWMFlag(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	repo := initTestGitRepo(t)
	writeFile := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"scripts/linux/container-test.sh", "scripts/lib/native-deps.sh", "scripts/lib/container-prune.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(rel, string(data), 0o755)
	}
	writeFile("scripts/linux/gui.Dockerfile", "FROM ubuntu:26.10\n", 0o644)
	writeFile("scripts/linux/ime.Dockerfile", "ARG BASE\nFROM ${BASE}\n", 0o644)
	writeFile("third_party/wgpu/linux-amd64/libwgpu_native.so", "so", 0o644)
	writeFile("third_party/accesskit/linux-amd64/libaccesskit.so", "so", 0o644)

	mockBin := t.TempDir()
	dockerLog := filepath.Join(mockBin, "docker.log")
	writeScript(t, mockBin, "go", `case "$*" in
  *"-components wgpu"*) echo "$PWD/third_party/wgpu/linux-amd64/libwgpu_native.so" ;;
  *"-components accesskit"*) echo "$PWD/third_party/accesskit/linux-amd64/libaccesskit.so" ;;
esac
`)
	writeScript(t, mockBin, "docker", `case "$1" in
  info) echo 8589934592 ;;
  image) exit 0 ;;
  ps) exit 0 ;;
  inspect) echo false ;;
  cp) exit 1 ;;
  rm) exit 0 ;;
  run) printf 'RUN %s\n' "$*" >>"`+dockerLog+`"; cat >/dev/null ;;
esac
`)
	runCT := func(groups ...string) string {
		_ = os.Remove(dockerLog)
		args := append([]string{filepath.Join(repo, "scripts", "linux", "container-test.sh"), "--arch", "amd64"}, groups...)
		cmd := exec.CommandContext(t.Context(), "bash", args...)
		cmd.Env = []string{
			"PATH=" + mockBin + ":" + os.Getenv("PATH"),
			"DOCKER_HOST=unix:///tmp/mock.sock",
			"AMBI_TEST_UNATTENDED=1",
			"AMBI_AUTO_FETCH=0",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("container-test.sh %v failed: %v\n%s", groups, err, out)
		}
		data, err := os.ReadFile(dockerLog)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	both := runCT("x11", "x11-wm")
	if !strings.Contains(both, "-e AMBI_X11_ONLY_WM=1") {
		t.Fatalf("x11 + x11-wm should pass AMBI_X11_ONLY_WM=1 to docker run:\n%s", both)
	}
	onlyWM := runCT("x11-wm")
	if strings.Contains(onlyWM, "-e AMBI_X11_ONLY_WM=1") {
		t.Fatalf("standalone x11-wm must NOT pass -e AMBI_X11_ONLY_WM=1:\n%s", onlyWM)
	}
}

func TestContainerTestLinuxAccessKitModes(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	repo := initTestGitRepo(t)
	writeFile := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"scripts/linux/container-test.sh", "scripts/lib/native-deps.sh", "scripts/lib/container-prune.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(rel, string(data), 0o755)
	}
	writeFile("scripts/linux/gui.Dockerfile", "FROM ubuntu:26.10\n", 0o644)
	writeFile("scripts/linux/ime.Dockerfile", "ARG BASE\nFROM ${BASE}\n", 0o644)
	writeFile("third_party/wgpu/linux-amd64/libwgpu_native.so", "so", 0o644)
	writeFile("third_party/accesskit/linux-amd64/libaccesskit.so", "so", 0o644)

	mockBin := t.TempDir()
	writeScript(t, mockBin, "go", `printf 'GO %s\n' "$*" >>"$MOCK_GO_LOG"
case "$*" in
  *"-components wgpu"*) echo "$PWD/third_party/wgpu/linux-amd64/libwgpu_native.so" ;;
  *"-components accesskit"*) echo "$PWD/third_party/accesskit/linux-amd64/libaccesskit.so" ;;
esac
`)
	writeScript(t, mockBin, "docker", `case "$1" in
  info) echo 8589934592 ;;
  image) exit 0 ;;
  ps) exit 0 ;;
  inspect) echo false ;;
  cp) exit 1 ;;
  rm) exit 0 ;;
  run)
    printf 'RUN %s\n' "$*" >>"$MOCK_DOCKER_LOG"
    tar -tf - >>"$MOCK_TAR_LOG"
    ;;
esac
`)
	runCT := func(t *testing.T, extraEnv []string, groups ...string) (int, string, string, string, string) {
		t.Helper()
		logDir := t.TempDir()
		dockerLog := filepath.Join(logDir, "docker.log")
		goLog := filepath.Join(logDir, "go.log")
		tarLog := filepath.Join(logDir, "tar.log")
		args := append([]string{filepath.Join(repo, "scripts", "linux", "container-test.sh"), "--arch", "amd64"}, groups...)
		cmd := exec.CommandContext(t.Context(), "bash", args...)
		cmd.Env = append([]string{
			"PATH=" + mockBin + ":" + os.Getenv("PATH"),
			"DOCKER_HOST=unix:///tmp/mock.sock",
			"AMBI_TEST_UNATTENDED=1",
			"AMBI_AUTO_FETCH=0",
			"MOCK_DOCKER_LOG=" + dockerLog,
			"MOCK_GO_LOG=" + goLog,
			"MOCK_TAR_LOG=" + tarLog,
		}, extraEnv...)
		out, err := cmd.CombinedOutput()
		rc := 0
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("container-test.sh failed to start: %v", err)
			}
			rc = cmd.ProcessState.ExitCode()
		}
		dLog, _ := os.ReadFile(dockerLog)
		gLog, _ := os.ReadFile(goLog)
		tLog, _ := os.ReadFile(tarLog)
		return rc, string(out), string(dLog), string(gLog), string(tLog)
	}

	// 1. Invalid values exit 1 before invoking docker.
	for _, bad := range []string{"2", "yes"} {
		rc, out, dLog, _, _ := runCT(t, []string{"AMBI_LINUX_ACCESSKIT=" + bad}, "x11")
		if rc != 1 || !strings.Contains(out, "AMBI_LINUX_ACCESSKIT must be 0 or 1") || dLog != "" {
			t.Fatalf("invalid AMBI_LINUX_ACCESSKIT=%q: rc=%d out=%s docker=%s", bad, rc, out, dLog)
		}
	}

	// 2. Unset and empty both default to 1 without forcing AMBI_ACCESSKIT=1 or AMBI_ATSPI_NATIVE=.
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{"unset_default", nil},
		{"empty_default", []string{"AMBI_LINUX_ACCESSKIT="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rc, out, dLog, gLog, tLog := runCT(t, tc.env, "x11", "wayland")
			if rc != 0 {
				t.Fatalf("rc=%d want 0\n%s", rc, out)
			}
			if !strings.Contains(gLog, "-components accesskit") || !strings.Contains(tLog, "third_party/accesskit/linux-amd64/libaccesskit.so") {
				t.Fatalf("default should stage accesskit: go=%s tar=%s", gLog, tLog)
			}
			if !strings.Contains(dLog, "-e AMBI_LINUX_ACCESSKIT=1") {
				t.Fatalf("default missing AMBI_LINUX_ACCESSKIT=1:\n%s", dLog)
			}
			for _, forbidden := range []string{"-e AMBI_ACCESSKIT=", "-e AMBI_ATSPI_NATIVE="} {
				if strings.Contains(dLog, forbidden) {
					t.Fatalf("default unexpectedly forced %q:\n%s", forbidden, dLog)
				}
			}
			if strings.Contains(dLog, "if [[ -d e2e ]]; then") {
				t.Fatalf("container script must not guard ./e2e/ with [[ -d e2e ]]:\n%s", dLog)
			}
			for _, want := range []string{
				"! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go",
				"x11_pkgs=(./internal/platform/x11/ ./internal/platform/sni/ ./e2e/)",
				"--- PASS: TestIdleWindowZeroFrameAndZeroAlloc",
				"inline inline-redraw-control inline-alloc-control",
			} {
				if !strings.Contains(dLog, want) {
					t.Fatalf("container script missing %q:\n%s", want, dLog)
				}
			}
		})
	}

	// 3. Explicit AMBI_LINUX_ACCESSKIT=0 skips staging, omits libaccesskit.so from payload tar,
	// forces AMBI_ATSPI_NATIVE=1, clears AMBI_ACCESSKIT/AMBI_ACCESSKIT_LIB, and runs atspi E2E.
	t.Run("zero_no_so_native_atspi", func(t *testing.T) {
		t.Parallel()
		rc, out, dLog, gLog, tLog := runCT(t, []string{"AMBI_LINUX_ACCESSKIT=0"}, "x11", "wayland")
		if rc != 0 {
			t.Fatalf("rc=%d want 0\n%s", rc, out)
		}
		if strings.Contains(gLog, "-components accesskit") || strings.Contains(tLog, "libaccesskit.so") {
			t.Fatalf("mode=0 unexpectedly staged accesskit: go=%s tar=%s", gLog, tLog)
		}
		for _, want := range []string{
			"-e AMBI_LINUX_ACCESSKIT=0",
			"-e AMBI_LINUX_ARCH=amd64",
			"-e AMBI_ATSPI_NATIVE=1",
			"-e AMBI_ACCESSKIT=",
			"-e AMBI_ACCESSKIT_LIB=",
			"ACCESSKIT_ABSENT=1",
			"AMBI_REQUIRE_ATSPI_CONSTANTS=1",
			"./internal/platform/atspi/",
			"./internal/platform/linuxdesktop/",
			"! -d e2e || ! -f e2e/hello_window_test.go || ! -f e2e/idle_window_test.go",
			"x11_pkgs=(./internal/platform/x11/ ./internal/platform/sni/ ./e2e/)",
		} {
			if !strings.Contains(dLog, want) {
				t.Fatalf("mode=0 missing %q:\n%s", want, dLog)
			}
		}
	})

	// 4. Explicit AMBI_LINUX_ACCESSKIT=1 forces AMBI_ACCESSKIT=1 and clears AMBI_ATSPI_NATIVE=.
	t.Run("explicit_one_forces_accesskit", func(t *testing.T) {
		t.Parallel()
		rc, out, dLog, gLog, tLog := runCT(t, []string{"AMBI_LINUX_ACCESSKIT=1"}, "x11", "wayland")
		if rc != 0 {
			t.Fatalf("rc=%d want 0\n%s", rc, out)
		}
		if !strings.Contains(gLog, "-components accesskit") || !strings.Contains(tLog, "third_party/accesskit/linux-amd64/libaccesskit.so") {
			t.Fatalf("mode=1 should stage accesskit: go=%s tar=%s", gLog, tLog)
		}
		for _, want := range []string{
			"-e AMBI_LINUX_ACCESSKIT=1",
			"-e AMBI_ACCESSKIT=1",
			"-e AMBI_ATSPI_NATIVE=",
		} {
			if !strings.Contains(dLog, want) {
				t.Fatalf("mode=1 missing %q:\n%s", want, dLog)
			}
		}
	})
}

func TestContainerTestVulkanNativeZeroWGPU(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(repoRoot, "scripts", "linux", "container-test.sh")
	scriptData, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	scriptText := string(scriptData)

	// 1. Static syntax check of the outer script and inner docker bash -c script,
	// and confirm vulkan-native is NOT in default `all`.
	if out, err := exec.CommandContext(t.Context(), "bash", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("bash -n container-test.sh failed: %v\n%s", err, out)
	}
	const innerStart = `"$run_image" timeout --kill-after=10s "$limit" bash -euo pipefail -c '`
	const innerEnd = "      ' bash \"$group\""
	startIdx := strings.Index(scriptText, innerStart)
	endIdx := strings.Index(scriptText, innerEnd)
	if startIdx < 0 || endIdx <= startIdx {
		t.Fatalf("could not locate inline docker bash script in container-test.sh")
	}
	innerScript := scriptText[startIdx+len(innerStart) : endIdx]
	innerFile := filepath.Join(t.TempDir(), "inner.sh")
	if err := os.WriteFile(innerFile, []byte(innerScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "bash", "-n", innerFile).CombinedOutput(); err != nil {
		t.Fatalf("bash -n inline docker script failed: %v\n%s", err, out)
	}
	if strings.Contains(scriptText, "for g in x11 x11-wm wayland sway ime gpu vulkan-native") {
		t.Fatalf("vulkan-native must not be added to default all group")
	}

	// Build a clean fixture repository WITHOUT third_party/wgpu or third_party/accesskit.
	setupRepo := func(t *testing.T, withDeps bool) string {
		t.Helper()
		repo := initTestGitRepo(t)
		writeFile := func(rel, content string, mode os.FileMode) {
			p := filepath.Join(repo, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), mode); err != nil {
				t.Fatal(err)
			}
		}
		for _, rel := range []string{"scripts/linux/container-test.sh", "scripts/lib/native-deps.sh", "scripts/lib/container-prune.sh"} {
			data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(rel, string(data), 0o755)
		}
		writeFile("scripts/linux/gui.Dockerfile", "FROM ubuntu:26.10\n", 0o644)
		writeFile("scripts/linux/ime.Dockerfile", "ARG BASE\nFROM ${BASE}\n", 0o644)
		if withDeps {
			writeFile("third_party/wgpu/linux-amd64/libwgpu_native.so", "so", 0o644)
			writeFile("third_party/accesskit/linux-amd64/libaccesskit.so", "so", 0o644)
		}
		return repo
	}

	mockBin := t.TempDir()
	writeScript(t, mockBin, "go", `printf 'GO %s\n' "$*" >>"$MOCK_GO_LOG"
case "$*" in
  *"-components wgpu"*) echo "$PWD/third_party/wgpu/linux-amd64/libwgpu_native.so" ;;
  *"-components accesskit"*) echo "$PWD/third_party/accesskit/linux-amd64/libaccesskit.so" ;;
esac
`)
	writeScript(t, mockBin, "docker", `case "$1" in
  info) echo 8589934592 ;;
  image) exit "${MOCK_IMAGE_RC:-0}" ;;
  ps) exit 0 ;;
  inspect) echo false ;;
  cp) exit 1 ;;
  rm) exit 0 ;;
  run)
    printf 'RUN %s\n' "$*" >>"$MOCK_DOCKER_LOG"
    tar -tf - >>"$MOCK_TAR_LOG"
    ;;
esac
`)
	runCT := func(t *testing.T, repo, arch string, extraEnv []string, groups ...string) (int, string, string, string, string) {
		t.Helper()
		logDir := t.TempDir()
		dockerLog := filepath.Join(logDir, "docker.log")
		goLog := filepath.Join(logDir, "go.log")
		tarLog := filepath.Join(logDir, "tar.log")
		args := append([]string{filepath.Join(repo, "scripts", "linux", "container-test.sh"), "--arch", arch}, groups...)
		cmd := exec.CommandContext(t.Context(), "bash", args...)
		cmd.Env = append([]string{
			"PATH=" + mockBin + ":" + os.Getenv("PATH"),
			"DOCKER_HOST=unix:///tmp/mock.sock",
			"AMBI_TEST_UNATTENDED=1",
			"AMBI_AUTO_FETCH=0",
			"MOCK_DOCKER_LOG=" + dockerLog,
			"MOCK_GO_LOG=" + goLog,
			"MOCK_TAR_LOG=" + tarLog,
		}, extraEnv...)
		out, err := cmd.CombinedOutput()
		rc := 0
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("container-test.sh failed to start: %v", err)
			}
			rc = cmd.ProcessState.ExitCode()
		}
		dLog, _ := os.ReadFile(dockerLog)
		gLog, _ := os.ReadFile(goLog)
		tLog, _ := os.ReadFile(tarLog)
		return rc, string(out), string(dLog), string(gLog), string(tLog)
	}

	// 2. Standalone vulkan-native works with zero third_party/wgpu and zero third_party/accesskit.
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run("standalone_no_deps_"+arch, func(t *testing.T) {
			t.Parallel()
			repo := setupRepo(t, false)
			rc, out, dLog, gLog, tLog := runCT(t, repo, arch, nil, "vulkan-native")
			if rc != 0 {
				t.Fatalf("rc=%d want 0\n%s", rc, out)
			}
			if gLog != "" {
				t.Fatalf("standalone vulkan-native unexpectedly invoked go: %s", gLog)
			}
			if strings.Contains(tLog, "libwgpu_native.so") || strings.Contains(tLog, "libaccesskit.so") {
				t.Fatalf("standalone vulkan-native tar unexpectedly contains native .so:\n%s", tLog)
			}
			for _, want := range []string{
				"-e AMBI_WGPU_LIB=",
				"timeout --kill-after=10s 1200s",
				"rm -rf third_party/wgpu",
				"unset AMBI_WGPU_LIB",
				"WGPU_ABSENT=1",
				"AMBI_REQUIRE_GPU=1 AMBI_REQUIRE_VULKAN=1 AMBI_VK_VALIDATION=1",
				"VK_DRIVER_FILES=",
				"xvfb-run",
				"weston --backend=headless",
				"TestSurfaceXlibLavapipeValidationAndPixels",
				"TestSurfaceWaylandLavapipeValidationAndPixels",
				"TestSurfaceWaylandColorManagementCoexistenceAndP3",
				"scripts/check-no-gpu-skip.sh",
				"./internal/gpu/vulkannative/...",
			} {
				if !strings.Contains(dLog, want) {
					t.Fatalf("standalone vulkan-native missing %q:\n%s", want, dLog)
				}
			}
		})
	}

	// 3. Combined x11 + vulkan-native stages wgpu for x11, and vulkan-native still physically wipes third_party/wgpu inside its container.
	t.Run("combined_x11_and_vulkan_native", func(t *testing.T) {
		t.Parallel()
		repo := setupRepo(t, true)
		rc, out, dLog, gLog, tLog := runCT(t, repo, "amd64", nil, "x11", "vulkan-native")
		if rc != 0 {
			t.Fatalf("rc=%d want 0\n%s", rc, out)
		}
		if !strings.Contains(gLog, "-components wgpu") || !strings.Contains(tLog, "third_party/wgpu/linux-amd64/libwgpu_native.so") {
			t.Fatalf("combined x11 + vulkan-native must still stage wgpu for x11: go=%s tar=%s", gLog, tLog)
		}
		if !strings.Contains(dLog, "rm -rf third_party/wgpu") || !strings.Contains(dLog, "WGPU_ABSENT=1") {
			t.Fatalf("combined vulkan-native container script missing zero-wgpu enforcement:\n%s", dLog)
		}
	})

	// 4. Unattended missing image returns exit code 2.
	t.Run("unattended_missing_image_exits_2", func(t *testing.T) {
		t.Parallel()
		repo := setupRepo(t, false)
		rc, out, dLog, _, _ := runCT(t, repo, "amd64", []string{"MOCK_IMAGE_RC=1"}, "vulkan-native")
		if rc != 2 || dLog != "" {
			t.Fatalf("missing image rc=%d want 2, docker=%q\n%s", rc, dLog, out)
		}
	})

	// 5. Default `all` must NOT include vulkan-native.
	t.Run("all_excludes_vulkan_native", func(t *testing.T) {
		t.Parallel()
		repo := setupRepo(t, true)
		rc, out, dLog, _, _ := runCT(t, repo, "amd64", nil, "all")
		if rc != 0 {
			t.Fatalf("all rc=%d want 0\n%s", rc, out)
		}
		if strings.Contains(dLog, "ambi-gui-vulkan-native-") {
			t.Fatalf("default `all` unexpectedly ran vulkan-native:\n%s", dLog)
		}
	})

	// 6. Usage line advertises vulkan-native.
	t.Run("usage_lists_vulkan_native", func(t *testing.T) {
		t.Parallel()
		cmd := exec.CommandContext(t.Context(), "bash", scriptPath)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "vulkan-native") {
			t.Fatalf("usage output = %q (err=%v), want vulkan-native", out, err)
		}
	})

	// 7. Standalone vulkan-native with pre-existing third_party/{wgpu,accesskit} exercises ls_excludes
	// and also passes with AMBI_LINUX_ACCESSKIT=0.
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{"with_existing_deps_default_ak", nil},
		{"with_existing_deps_ak_zero", []string{"AMBI_LINUX_ACCESSKIT=0"}},
		{"passthrough_mesa_vk_wsi_debug", []string{"MESA_VK_WSI_DEBUG=sync"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := setupRepo(t, true)
			rc, out, dLog, gLog, tLog := runCT(t, repo, "amd64", tc.env, "vulkan-native")
			if rc != 0 {
				t.Fatalf("rc=%d want 0\n%s", rc, out)
			}
			if gLog != "" {
				t.Fatalf("standalone vulkan-native unexpectedly invoked go: %s", gLog)
			}
			if strings.Contains(tLog, "libwgpu_native.so") || strings.Contains(tLog, "libaccesskit.so") {
				t.Fatalf("ls_excludes failed to strip native .so from payload.tar:\n%s", tLog)
			}
			if tc.name == "passthrough_mesa_vk_wsi_debug" {
				if !strings.Contains(dLog, "-e MESA_VK_WSI_DEBUG=sync") {
					t.Fatalf("explicit MESA_VK_WSI_DEBUG was not passed through:\n%s", dLog)
				}
			} else if strings.Contains(dLog, "-e MESA_VK_WSI_DEBUG=") {
				t.Fatalf("unset MESA_VK_WSI_DEBUG should be left for container drift probe:\n%s", dLog)
			}
		})
	}

	// 8. Exercise run_vk_step and vk_step_wayland directly to prove no silent errexit,
	// full PIPESTATUS checking (tee failure), nested multi-space SKIP detection, and named PASS checks.
	t.Run("run_vk_step_and_wayland_errexit_contracts", func(t *testing.T) {
		t.Parallel()
		vkStart := strings.Index(innerScript, "            run_vk_step() {")
		vkEnd := strings.Index(innerScript, "            export -f run_vk_step")
		if vkStart < 0 || vkEnd <= vkStart {
			t.Fatal("could not locate run_vk_step..export block in container-test.sh")
		}
		vkFuncs := innerScript[vkStart:vkEnd]
		stubRepo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(stubRepo, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		skipCheck, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "check-no-gpu-skip.sh"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stubRepo, "scripts", "check-no-gpu-skip.sh"), skipCheck, 0o755); err != nil {
			t.Fatal(err)
		}
		runVKHarness := func(t *testing.T, extraBin, scriptBody string) (int, string) {
			t.Helper()
			src := "set -euo pipefail\n" + vkFuncs + "\n" + scriptBody
			cmd := exec.CommandContext(t.Context(), "bash", "-c", src)
			cmd.Dir = stubRepo
			pathVal := os.Getenv("PATH")
			if extraBin != "" {
				pathVal = extraBin + ":" + pathVal
			}
			cmd.Env = []string{"PATH=" + pathVal}
			out, err := cmd.CombinedOutput()
			if err != nil {
				if cmd.ProcessState == nil {
					t.Fatalf("harness failed to start: %v", err)
				}
				return cmd.ProcessState.ExitCode(), string(out)
			}
			return 0, string(out)
		}

		// Clean pass with all three named offscreen Lavapipe tests succeeds.
		passLog := filepath.Join(t.TempDir(), "pass.log")
		goodBody := `run_vk_step ` + passLog + ` "^--- PASS: TestProbeRuntimeLavapipe \(" "^--- PASS: TestProbeRuntimeValidationLayer \(" "^--- PASS: TestLavapipeSevenPipelinesValidationClean \(" -- bash -c 'printf "%s\n" "--- PASS: TestProbeRuntimeLavapipe (0.01s)" "--- PASS: TestProbeRuntimeValidationLayer (0.01s)" "--- PASS: TestLavapipeSevenPipelinesValidationClean (0.02s)"'`
		if rc, out := runVKHarness(t, "", goodBody); rc != 0 {
			t.Fatalf("clean run_vk_step rc=%d want 0:\n%s", rc, out)
		}

		// 8-space indented nested subtest SKIP must fail.
		skipLog := filepath.Join(t.TempDir(), "skip.log")
		nestedSkipBody := `run_vk_step ` + skipLog + ` "^--- PASS: TestProbeRuntimeLavapipe \(" -- bash -c 'printf "%s\n" "--- PASS: TestProbeRuntimeLavapipe (0.01s)" "        --- SKIP: TestOuter/mid/leaf (0.00s)"'`
		if rc, out := runVKHarness(t, "", nestedSkipBody); rc == 0 || !strings.Contains(out, "skipped or did not run") {
			t.Fatalf("8-space nested SKIP rc=%d want non-zero:\n%s", rc, out)
		}

		// Missing one named Lavapipe PASS must fail.
		missLog := filepath.Join(t.TempDir(), "miss.log")
		missPassBody := `run_vk_step ` + missLog + ` "^--- PASS: TestProbeRuntimeLavapipe \(" "^--- PASS: TestLavapipeSevenPipelinesValidationClean \(" -- bash -c 'printf "%s\n" "--- PASS: TestProbeRuntimeLavapipe (0.01s)"'`
		if rc, out := runVKHarness(t, "", missPassBody); rc == 0 || !strings.Contains(out, "TestLavapipeSevenPipelinesValidationClean") {
			t.Fatalf("missing named PASS rc=%d want non-zero:\n%s", rc, out)
		}

		// Failing tee must fail even when the test command exits 0.
		badTeeDir := t.TempDir()
		writeScript(t, badTeeDir, "tee", "exit 1\n")
		teeLog := filepath.Join(t.TempDir(), "tee.log")
		if err := os.WriteFile(teeLog, []byte("--- PASS: TestProbeRuntimeLavapipe (0.01s)\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		teeBody := `run_vk_step ` + teeLog + ` "^--- PASS: TestProbeRuntimeLavapipe \(" -- true`
		if rc, out := runVKHarness(t, badTeeDir, teeBody); rc == 0 || !strings.Contains(out, "tee=1") {
			t.Fatalf("failing tee rc=%d want non-zero with tee=1:\n%s", rc, out)
		}

		// Prep command failure inside vk_step_wayland must abort via errexit under bash -euo pipefail -c.
		badPyDir := t.TempDir()
		writeScript(t, badPyDir, "python3", "echo boom >&2; exit 42\n")
		errexitBody := "export -f run_vk_step vk_step_wayland\nvk_rc=0\nbash -euo pipefail -c vk_step_wayland || vk_rc=1\nexit \"$vk_rc\"\n"
		if rc, out := runVKHarness(t, badPyDir, errexitBody); rc != 1 || !strings.Contains(out, "boom") || strings.Contains(out, "CLOCK_MONOTONIC") {
			t.Fatalf("vk_step_wayland prep failure rc=%d want 1 without CLOCK_MONOTONIC:\n%s", rc, out)
		}

		// Explicit empty MESA_VK_WSI_DEBUG="" must skip the clock drift probe instead of overriding it.
		writeScript(t, badPyDir, "weston", "exit 1\n")
		emptyWsiBody := "export MESA_VK_WSI_DEBUG=\"\"\nexport -f run_vk_step vk_step_wayland\nbash -euo pipefail -c vk_step_wayland\n"
		if rc, out := runVKHarness(t, badPyDir, emptyWsiBody); rc == 0 || strings.Contains(out, "boom") || strings.Contains(out, "CLOCK_MONOTONIC") {
			t.Fatalf("explicit empty MESA_VK_WSI_DEBUG unexpectedly ran clock drift probe (rc=%d):\n%s", rc, out)
		}
	})
}

func TestVMTestMultiBatchDuplicateBasenamesAndTar(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(t.TempDir(), "repo with spaces")
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(baseDir, "ambi")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.name", "t"}, {"config", "user.email", "t@e"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeFile := func(rel, content string, mode os.FileMode) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"scripts/windows/vm-test.sh", "scripts/windows/vm-foreground.ps1", "scripts/lib/native-deps.sh", "scripts/check-no-gpu-skip.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(rel, string(data), 0o755)
	}
	writeFile("go.mod", "module example.com/vmbatch\n\ngo 1.27\n", 0o644)
	writeFile("a/util/util_test.go", "package util\nimport \"testing\"\nfunc TestA(t *testing.T) {}\n", 0o644)
	writeFile("b/util/util_test.go", "package util\nimport \"testing\"\nfunc TestB(t *testing.T) {}\n", 0o644)
	writeFile("c/other/other_test.go", "package other\nimport \"testing\"\nfunc TestC(t *testing.T) {}\n", 0o644)
	writeFile("d/util/v10/util_test.go", "package util\nimport \"testing\"\nfunc TestD(t *testing.T) {}\n", 0o644)
	if err := os.WriteFile(filepath.Join(repo, "data.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "data.txt"), filepath.Join(repo, "link.txt")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "fixture"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	mockBin := t.TempDir()
	fwDir := filepath.Join(mockBin, "share", "qemu")
	if err := os.MkdirAll(fwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"edk2-aarch64-code.fd", "edk2-arm-vars.fd"} {
		if err := os.WriteFile(filepath.Join(fwDir, f), []byte("fw"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeScript(t, filepath.Join(mockBin, "bin"), "qemu-system-aarch64", "printf 'VM status: paused (shutdown)\\n'\nwhile IFS= read -r cmd; do [[ $cmd == quit ]] && break; done\n")
	writeScript(t, filepath.Join(mockBin, "bin"), "mformat", "exit 0\n")
	writeScript(t, filepath.Join(mockBin, "bin"), "qemu-img", "for a in \"$@\"; do last=$a; done; touch \"$last\"\n")
	jobOut := filepath.Join(t.TempDir(), "job")
	writeScript(t, filepath.Join(mockBin, "bin"), "mcopy", `for a in "$@"; do last=$a; done
for a in "$@"; do
  if [[ -d $a && -f $a/run.cmd ]]; then
    rm -rf "$MOCK_JOB_OUT"
    cp -R "$a" "$MOCK_JOB_OUT"
    exit 0
  fi
  if [[ $a == ::/ambi-job/result.log ]]; then
    printf '### pkg\nPASS\n' >"$last"
    exit 0
  fi
  if [[ $a == ::/ambi-job/* ]]; then
    exit 1
  fi
done
exit 1
`)
	writeScript(t, filepath.Join(mockBin, "bin"), "mtype", "echo 0\n")
	vmDir := t.TempDir()
	for _, f := range []string{"windows.qcow2", "windows-vars.fd"} {
		if err := os.WriteFile(filepath.Join(vmDir, f), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "bash", filepath.Join(repo, "scripts", "windows", "vm-test.sh"), "./a/...", "./b/...", "./c/...", "./d/...")
	cmd.Env = append(os.Environ(),
		"PATH="+filepath.Join(mockBin, "bin")+":"+os.Getenv("PATH"),
		"AMBI_VM_ACCEL=hvf",
		"AMBI_VM_ARCH=arm64",
		"AMBI_VM_DIR="+vmDir,
		"AMBI_TEST_UNATTENDED=1",
		"MOCK_JOB_OUT="+jobOut,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("vm-test multi-batch failed: %v\n%s", err, out)
	}
	// Both duplicate-basename util packages (including /v10) and other must land as distinct renamed binaries in order.
	for _, bin := range []string{"a_util.test.exe", "b_util.test.exe", "c_other.test.exe", "d_util_v10.test.exe"} {
		if _, err := os.Stat(filepath.Join(jobOut, "bin", bin)); err != nil {
			t.Fatalf("missing renamed binary %s: %v", bin, err)
		}
	}
	// Symlink target must be dereferenced into a regular file by tar -h.
	linkInfo, err := os.Lstat(filepath.Join(jobOut, "src", "link.txt"))
	if err != nil || !linkInfo.Mode().IsRegular() {
		t.Fatalf("link.txt should be dereferenced regular file, info=%v err=%v", linkInfo, err)
	}
	runCmd, err := os.ReadFile(filepath.Join(jobOut, "run.cmd"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(runCmd)
	ia := strings.Index(text, "### example.com/vmbatch/a/util")
	ib := strings.Index(text, "### example.com/vmbatch/b/util")
	ic := strings.Index(text, "### example.com/vmbatch/c/other")
	id := strings.Index(text, "### example.com/vmbatch/d/util/v10")
	if ia < 0 || ib <= ia || ic <= ib || id <= ic {
		t.Fatalf("run.cmd ordering mismatch:\n%s", text)
	}
}

func TestMacGUIScript(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := writeScript(t, dir, "native", `ak="${AMBI_ACCESSKIT-<unset>}"
if [ "$1" = "-test.list" ]; then echo TestGUIAccessKitSmoke; fi
if [ "$1" = "-test.skip" ] || [ "$2" = "-test.skip" ]; then
  echo "test-skip:$ak" >> "$CALL_LOG"
fi
if [ "$1" = "-test.run" ] || [ "$2" = "-test.run" ]; then
  echo "test-run:$ak" >> "$CALL_LOG"
fi
if [ "$MODE" = "$1" ] || [ "$MODE" = "$2" ]; then
  echo "panic: unexpected" >&2
  exit 2
fi
`)
	writeScript(t, dir, "go", `ak="${AMBI_ACCESSKIT-<unset>}"
if [ "$1" = "run" ]; then
  if [ "$3" = "install" ]; then
    echo "install:$*" >> "$CALL_LOG"
    echo "unexpected install invocation: $*" >&2
    exit 1
  fi
  if [ "$OMIT_ACCESSKIT" = "1" ]; then
    case "$*" in
      *accesskit*) exit 1 ;;
    esac
  fi
  echo "$NATIVE"
  exit 0
elif [ "$2" = "-c" ]; then
  cp "$NATIVE" "$4"
elif [ "$2" = "-tags" ] && [ "$3" = "ambi_metrics" ]; then
  case "$7" in
    *TestAccessKitExternalEventNotification*)
      echo "ambi_metrics_accesskit:$ak" >> "$CALL_LOG"
      if [ "$MODE" = "ambi-metrics-fail" ]; then
        echo "panic: accesskit ambi_metrics test crashed" >&2
        exit 2
      fi
      ;;
    *)
      echo "ambi_metrics_native:$ak" >> "$CALL_LOG"
      if [ "$MODE" = "native-ambi-metrics-fail" ]; then
        echo "panic: native ambi_metrics test crashed" >&2
        exit 2
      fi
      ;;
  esac
elif [ "$4" = "./e2e/" ]; then
  echo "e2e:$ak" >> "$CALL_LOG"
  case "$MODE" in
    pass|accesskit-missing|outer-env-isolated|ambi-metrics-fail|native-ambi-metrics-fail)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      echo "--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.06s)"
      ;;
    hello-missing)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      ;;
    hello-skip)
      echo "    --- SKIP: TestHelloInWindow/agent (0.00s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      ;;
    idle-missing)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      ;;
    idle)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      ;;
    onnextframe-skip)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      echo "    --- SKIP: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/threaded (0.01s)"
      echo "--- PASS: TestOnNextFrameInWindow (0.02s)"
      ;;
    onnextframe-missing)
      echo "    --- PASS: TestHelloInWindow/agent (0.01s)"
      echo "    --- PASS: TestHelloInWindow/default-cold-start (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)"
      echo "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)"
      echo "    --- PASS: TestOnNextFrameInWindow (0.01s)"
      ;;
  esac
fi
`)
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	scriptSources := map[string][]byte{}
	for _, rel := range []string{"scripts/mac-gui-check.sh", "scripts/lib/native-deps.sh", "scripts/check-no-gpu-skip.sh"} {
		data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		scriptSources[rel] = data
	}
	makeMacFixture := func(t *testing.T, withE2EDir bool, e2eFiles ...string) string {
		t.Helper()
		repo := t.TempDir()
		dirs := []string{"scripts/lib", "internal/platform/darwin"}
		if withE2EDir {
			dirs = append(dirs, "e2e")
		}
		for _, sub := range dirs {
			if err := os.MkdirAll(filepath.Join(repo, filepath.FromSlash(sub)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for rel, data := range scriptSources {
			if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(rel)), data, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if withE2EDir {
			for _, f := range e2eFiles {
				if err := os.WriteFile(filepath.Join(repo, "e2e", f), []byte("package e2e\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		return filepath.Join(repo, "scripts", "mac-gui-check.sh")
	}

	defaultMacE2E := []string{"hello_window_test.go", "idle_window_test.go"}

	for _, tc := range []struct {
		mode                string
		omitE2EDir          bool
		e2eFiles            []string
		want                int
		omitAccessKit       bool
		invalidAccessKitEnv bool
		outerAK             string
		wantTestSkip        bool
		wantTestRun         bool
		wantNativeMetrics   bool
		wantAccessKitMetric bool
		wantE2E             bool
	}{
		{mode: "pass", want: 0, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "missing-e2e-dir", omitE2EDir: true, want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: false},
		{mode: "missing-idle-file", e2eFiles: []string{"hello_window_test.go"}, want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: false},
		{mode: "hello-missing", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "hello-skip", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "accesskit-missing", want: 0, omitAccessKit: true, wantTestSkip: true, wantNativeMetrics: true, wantE2E: true},
		{mode: "invalid-accesskit-env", want: 1, invalidAccessKitEnv: true},
		{mode: "outer-env-isolated", want: 0, outerAK: "1", wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "native-ambi-metrics-fail", want: 1, wantTestSkip: true, wantNativeMetrics: true},
		{mode: "ambi-metrics-fail", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true},
		{mode: "idle-missing", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "idle", want: 2, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "onnextframe-skip", e2eFiles: []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go"}, want: 2, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "onnextframe-missing", e2eFiles: []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go"}, want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true, wantAccessKitMetric: true, wantE2E: true},
		{mode: "-test.list", want: 1},
		{mode: "-test.skip", want: 1, wantTestSkip: true},
		{mode: "-test.run", want: 1, wantTestSkip: true, wantTestRun: true, wantNativeMetrics: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			files := tc.e2eFiles
			if files == nil && !tc.omitE2EDir {
				files = defaultMacE2E
			}
			scriptPath := makeMacFixture(t, !tc.omitE2EDir, files...)
			callLog := filepath.Join(t.TempDir(), "calls.log")
			env := []string{
				"AMBI_WGPU_LIB=" + bin,
				"NATIVE=" + bin,
				"MODE=" + tc.mode,
				"CALL_LOG=" + callLog,
			}
			if tc.outerAK != "" {
				env = append(env, "AMBI_ACCESSKIT="+tc.outerAK)
			}
			switch {
			case tc.omitAccessKit:
				env = append(env, "OMIT_ACCESSKIT=1", "AMBI_AUTO_FETCH=1")
			case tc.invalidAccessKitEnv:
				env = append(env, "AMBI_ACCESSKIT_LIB="+filepath.Join(dir, "does-not-exist.dylib"))
			default:
				env = append(env, "AMBI_ACCESSKIT_LIB="+bin)
			}
			runGateScript(t, dir, scriptPath, tc.want, env...)
			raw, _ := os.ReadFile(callLog)
			calls := string(raw)
			check := func(entry string, want bool) {
				t.Helper()
				if got := strings.Contains(calls, entry); got != want {
					t.Errorf("mode=%s %q present=%v, want %v (calls=%q)", tc.mode, entry, got, want, calls)
				}
			}
			check("test-skip:<unset>", tc.wantTestSkip)
			check("ambi_metrics_native:<unset>", tc.wantNativeMetrics)
			check("e2e:<unset>", tc.wantE2E)
			check("test-run:1", tc.wantTestRun)
			check("ambi_metrics_accesskit:1", tc.wantAccessKitMetric)
			if strings.Contains(calls, "test-skip:1") || strings.Contains(calls, "ambi_metrics_native:1") || strings.Contains(calls, "e2e:1") {
				t.Errorf("mode=%s leaked AMBI_ACCESSKIT=1 into default flow (calls=%q)", tc.mode, calls)
			}
			if strings.Contains(calls, "install:") {
				t.Errorf("mode=%s unexpectedly invoked ambi-dependencies install (calls=%q)", tc.mode, calls)
			}
		})
	}
}

func TestX11ScriptLayeredE2E(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	scriptSrc, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "linux", "x11-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	helperSrc, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "lib", "linux-test-helpers.sh"))
	if err != nil {
		t.Fatal(err)
	}

	stubDir := t.TempDir()
	writeScript(t, stubDir, "Xorg", `sleep 10`)
	writeScript(t, stubDir, "xauth", `exit 0`)
	writeScript(t, stubDir, "xdpyinfo", `exit 0`)
	writeScript(t, stubDir, "go", `printf '%s\n' "$*" >>"$GO_LOG"
if [[ $1 == list ]]; then
  if [[ -n ${MOCK_GO_LIST_FILE:-} ]]; then
    cat "$MOCK_GO_LIST_FILE"
  elif [[ -n ${MOCK_GO_LIST_OUT:-} ]]; then
    printf '%s\n' "$MOCK_GO_LIST_OUT"
  fi
  exit 0
fi
if [[ -n ${MOCK_PASS1_OUT:-} ]]; then
  verbose=0
  for a in "$@"; do
    case "$a" in
      -v|--v|-v=true|--v=true|-test.v|--test.v|-test.v=true|--test.v=true)
        verbose=1
        ;;
      -v=false|--v=false|-test.v=false|--test.v=false)
        verbose=0
        ;;
    esac
  done
  if ((verbose)); then
    printf '%s' "$MOCK_PASS1_OUT"
  else
    grep -Ev '^[[:space:]]*(=== RUN|--- (PASS|SKIP):)' <<<"$MOCK_PASS1_OUT" || true
  fi
  exit 0
fi
case "$*" in
  *"^TestHelloInWindow$"*)
    printf '%s' "${MOCK_HELLO_OUT:-}"
    ;;
  *"^TestIdleWindowZeroFrameAndZeroAlloc$"*)
    printf '%s' "${MOCK_IDLE_OUT:-}"
    ;;
  *"^TestOnNextFrameInWindow$"*)
    printf '%s' "${MOCK_ONF_OUT:-}"
    ;;
  *)
    printf '=== RUN   TestX11Smoke\n--- PASS: TestX11Smoke (0.01s)\nPASS\n'
    ;;
esac
`)

	const helloPass = "    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\nPASS\n"
	const idlePass = "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.06s)\nPASS\n"
	const onfPass = "    --- PASS: TestOnNextFrameInWindow/inline (0.01s)\n--- PASS: TestOnNextFrameInWindow (0.01s)\nPASS\n"

	makeX11Repo := func(t *testing.T, e2eFiles ...string) string {
		t.Helper()
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, "scripts", "linux"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "scripts", "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "linux", "x11-test.sh"), scriptSrc, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "lib", "linux-test-helpers.sh"), helperSrc, 0o755); err != nil {
			t.Fatal(err)
		}
		if len(e2eFiles) > 0 {
			if err := os.MkdirAll(filepath.Join(repo, "e2e"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range e2eFiles {
				if err := os.WriteFile(filepath.Join(repo, "e2e", f), []byte("package e2e\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		return filepath.Join(repo, "scripts", "linux", "x11-test.sh")
	}

	cases := []struct {
		name      string
		e2eFiles  []string
		helloOut  string
		idleOut   string
		onfOut    string
		wantRC    int
		wantHello bool
		wantIdle  bool
		wantONF   bool
	}{
		{
			name:   "missing_e2e_dir_fails",
			wantRC: 1,
		},
		{
			name:     "missing_idle_file_fails",
			e2eFiles: []string{"hello_window_test.go"},
			wantRC:   1,
		},
		{
			name:      "hello_and_idle_pass",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			helloOut:  helloPass,
			idleOut:   idlePass,
			wantRC:    0,
			wantHello: true,
			wantIdle:  true,
		},
		{
			name:      "hello_missing_subtest_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			helloOut:  "    --- PASS: TestHelloInWindow/agent (0.01s)\nPASS\n",
			idleOut:   idlePass,
			wantRC:    1,
			wantHello: true,
		},
		{
			name:      "hello_skip_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			helloOut:  "    --- SKIP: TestHelloInWindow/agent (0.00s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\nPASS\n",
			idleOut:   idlePass,
			wantRC:    1,
			wantHello: true,
		},
		{
			name:      "idle_missing_subtest_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			helloOut:  helloPass,
			idleOut:   "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.01s)\nPASS\n",
			wantRC:    1,
			wantHello: true,
			wantIdle:  true,
		},
		{
			name:      "idle_skip_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			helloOut:  helloPass,
			idleOut:   "    --- SKIP: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.00s)\nPASS\n",
			wantRC:    1,
			wantHello: true,
			wantIdle:  true,
		},
		{
			name:      "hello_idle_and_onf_all_run",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go"},
			helloOut:  helloPass,
			idleOut:   idlePass,
			onfOut:    onfPass,
			wantRC:    0,
			wantHello: true,
			wantIdle:  true,
			wantONF:   true,
		},
		{
			name:      "onf_missing_pass_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go"},
			helloOut:  helloPass,
			idleOut:   idlePass,
			onfOut:    "    --- SKIP: TestOnNextFrameInWindow/inline (0.00s)\nPASS\n",
			wantRC:    1,
			wantHello: true,
			wantIdle:  true,
			wantONF:   true,
		},
		{
			name:      "onf_deep_nested_skip_fails",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go"},
			helloOut:  helloPass,
			idleOut:   idlePass,
			onfOut:    "        --- SKIP: TestOnNextFrameInWindow/inline/leaf (0.00s)\n" + onfPass,
			wantRC:    1,
			wantHello: true,
			wantIdle:  true,
			wantONF:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scriptPath := makeX11Repo(t, tc.e2eFiles...)
			goLog := filepath.Join(t.TempDir(), "go.log")
			runGateScript(t, stubDir, scriptPath, tc.wantRC,
				"AMBI_X11_GPU=1",
				"AMBI_GUI_TESTS=1",
				"AMBI_X11_OPENBOX=0",
				"GO_LOG="+goLog,
				"MOCK_HELLO_OUT="+tc.helloOut,
				"MOCK_IDLE_OUT="+tc.idleOut,
				"MOCK_ONF_OUT="+tc.onfOut,
			)
			raw, _ := os.ReadFile(goLog)
			calls := string(raw)
			if got := strings.Contains(calls, "^TestHelloInWindow$"); got != tc.wantHello {
				t.Fatalf("hello run=%v want %v\ncalls:\n%s", got, tc.wantHello, calls)
			}
			if got := strings.Contains(calls, "^TestIdleWindowZeroFrameAndZeroAlloc$"); got != tc.wantIdle {
				t.Fatalf("idle run=%v want %v\ncalls:\n%s", got, tc.wantIdle, calls)
			}
			if got := strings.Contains(calls, "^TestOnNextFrameInWindow$"); got != tc.wantONF {
				t.Fatalf("onf run=%v want %v\ncalls:\n%s", got, tc.wantONF, calls)
			}
		})
	}

	largeGoListFile := filepath.Join(t.TempDir(), "go-list-large.txt")
	var largeListBuf strings.Builder
	largeListBuf.WriteString("example.com/custom/e2e\n")
	for i := range 4000 {
		largeListBuf.WriteString("example.com/custom/internal/pkg")
		largeListBuf.WriteString(strconv.Itoa(i))
		largeListBuf.WriteByte('\n')
	}
	if err := os.WriteFile(largeGoListFile, []byte(largeListBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	pkgsCases := []struct {
		name           string
		pkgs           string
		goMod          string
		withNativeDeps bool
		e2eFiles       []string
		args           []string
		extraEnv       []string
		pass1Out       string
		wantRC         int
		wantGoSub      string
		forbidGoRun    bool
	}{
		{
			name:      "pkgs_e2e_timeout_auto_verbose_passes",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			args:      []string{"-timeout", "5m"},
			pass1Out:  helloPass + idlePass,
			wantRC:    0,
			wantGoSub: "-v -timeout 5m ./e2e",
		},
		{
			name:     "pkgs_e2e_run_flag_without_opt_in_enforces_idle_pass",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-run=^TestHelloInWindow$"},
			pass1Out: helloPass,
			wantRC:   1,
		},
		{
			name:     "pkgs_e2e_complex_flags_without_opt_in_enforces_idle_pass",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-skip", "TestOther", "-cpuprofile", "-run=foo"},
			pass1Out: helloPass,
			wantRC:   1,
		},
		{
			name:     "pkgs_e2e_quoted_goflags_without_opt_in_enforces_idle_pass",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-timeout", "5m"},
			extraEnv: []string{`GOFLAGS="-tags=foo -run=bar"`},
			pass1Out: helloPass,
			wantRC:   1,
		},
		{
			name:      "pkgs_e2e_allow_filtered_opt_in_allows_hello_only",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			args:      []string{"-run=^TestHelloInWindow$"},
			extraEnv:  []string{"AMBI_ALLOW_FILTERED_E2E=1"},
			pass1Out:  helloPass,
			wantRC:    0,
			wantGoSub: "-v -run=^TestHelloInWindow$ ./e2e",
		},
		{
			name:      "pkgs_e2e_allow_filtered_opt_in_still_rejects_skip",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			args:      []string{"-run=^TestHelloInWindow$"},
			extraEnv:  []string{"AMBI_ALLOW_FILTERED_E2E=1"},
			pass1Out:  "    --- SKIP: TestHelloInWindow/agent (0.00s)\nPASS\n",
			wantRC:    1,
			wantGoSub: "-v -run=^TestHelloInWindow$ ./e2e",
		},
		{
			name:      "pkgs_e2e_allow_filtered_opt_in_rejects_zero_pass_lines",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			args:      []string{"-run=^TestCustom$", "-v=false"},
			extraEnv:  []string{"AMBI_ALLOW_FILTERED_E2E=1"},
			pass1Out:  "PASS\n",
			wantRC:    1,
			wantGoSub: "-v -run=^TestCustom$ -v=false ./e2e",
		},
		{
			name:      "pkgs_e2e_allow_filtered_opt_in_allows_any_nonempty_pass_line",
			e2eFiles:  []string{"hello_window_test.go", "idle_window_test.go"},
			args:      []string{"-run=^TestCustom$"},
			extraEnv:  []string{"AMBI_ALLOW_FILTERED_E2E=1"},
			pass1Out:  "--- PASS: TestCustom (0.01s)\nPASS\n",
			wantRC:    0,
			wantGoSub: "-v -run=^TestCustom$ ./e2e",
		},
		{
			name:     "pkgs_e2e_allow_filtered_opt_in_verbose_false_suppresses_pass_but_fails_when_unfiltered",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-v=false"},
			pass1Out: helloPass + idlePass,
			wantRC:   1,
		},
		{
			name:     "pkgs_e2e_unfiltered_missing_idle_fails",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-timeout", "5m"},
			pass1Out: helloPass,
			wantRC:   1,
		},
		{
			name:        "pkgs_e2e_missing_e2e_dir_fails",
			args:        []string{"-timeout", "5m"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:        "pkgs_e2e_missing_idle_file_fails",
			e2eFiles:    []string{"hello_window_test.go"},
			args:        []string{"-timeout", "5m"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:        "pkgs_full_module_e2e_missing_idle_fails",
			pkgs:        "github.com/linuxsong/ambi/e2e",
			e2eFiles:    []string{"hello_window_test.go"},
			args:        []string{"-timeout", "5m"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:        "pkgs_full_module_wildcard_missing_e2e_dir_fails",
			pkgs:        "github.com/linuxsong/ambi/...",
			args:        []string{"-timeout", "5m"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:        "pkgs_ellipsis_missing_e2e_dir_fails",
			pkgs:        "...",
			args:        []string{"-timeout", "5m"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:     "pkgs_full_module_e2e_unfiltered_missing_idle_pass_fails",
			pkgs:     "github.com/linuxsong/ambi/e2e",
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			args:     []string{"-timeout", "5m"},
			pass1Out: helloPass,
			wantRC:   1,
		},
		{
			name:        "pkgs_go_list_expanded_e2e_missing_idle_fails",
			pkgs:        "./core/../e2e",
			goMod:       "module example.com/custom\n\ngo 1.24\n",
			e2eFiles:    []string{"hello_window_test.go"},
			args:        []string{"-timeout", "5m"},
			extraEnv:    []string{"MOCK_GO_LIST_OUT=example.com/custom/e2e"},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:           "pkgs_wildcard_e2e_suffix_with_sibling_pkg_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps ./e2e...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_wildcard_e2_prefix_with_sibling_pkg_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps ./e2...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_module_e2_prefix_with_sibling_pkg_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps example.com/custom/e2...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:        "pkgs_go_list_large_output_e2e_first_avoids_sigpipe",
			pkgs:        "./alias_target",
			goMod:       "module example.com/custom\n\ngo 1.24\n",
			e2eFiles:    []string{"hello_window_test.go"},
			args:        []string{"-timeout", "5m"},
			extraEnv:    []string{"MOCK_GO_LIST_FILE=" + largeGoListFile},
			pass1Out:    helloPass + idlePass,
			wantRC:      1,
			forbidGoRun: true,
		},
		{
			name:           "pkgs_cleaned_all_slash_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps all/",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_all_dot_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps all/.",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_all_double_slash_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps all//",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_all_dotdot_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps all/../all",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_meta_work_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps work",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_work_slash_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps work/",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_work_dot_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps work/.",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_work_double_slash_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps work//",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_cleaned_work_dotdot_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps work/../work",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_backslash_e2e_wildcard_missing_e2e_dir_fails",
			pkgs:           `./internal/nativedeps .\e2e...`,
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_backslash_e2_wildcard_missing_e2e_dir_fails",
			pkgs:           `./internal/nativedeps .\e2...`,
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_repo_abs_e2e_wildcard_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps <REPO_ABS>/e2e...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_parent_traversal_e2e_wildcard_missing_e2e_dir_fails",
			pkgs:           "./internal/nativedeps ./../<REPO_BASE>/e2e...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			extraEnv:       []string{"MOCK_GO_LIST_OUT=example.com/custom/internal/nativedeps"},
			pass1Out:       "PASS\n",
			wantRC:         1,
			forbidGoRun:    true,
		},
		{
			name:           "pkgs_local_dot_all_not_treated_as_e2e",
			pkgs:           "./all",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_local_dot_all_slash_not_treated_as_e2e",
			pkgs:           "./all/",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_local_dot_work_not_treated_as_e2e",
			pkgs:           "./work",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_local_dot_work_slash_not_treated_as_e2e",
			pkgs:           "./work/",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_wildcard_work_suffix_not_treated_as_e2e",
			pkgs:           "work...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_wildcard_work_subtree_not_treated_as_e2e",
			pkgs:           "work/...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_nested_local_wildcard_e2e_not_treated_as_root_e2e",
			pkgs:           "./.../e2e",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_root_abs_e2e_not_treated_as_repo_e2e",
			pkgs:           "/e2e",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
		{
			name:           "pkgs_outside_abs_e2e_wildcard_not_treated_as_repo_e2e",
			pkgs:           "/nonexistent/other/e2e...",
			goMod:          "module example.com/custom\n\ngo 1.24\n",
			withNativeDeps: true,
			args:           []string{"-timeout", "5m"},
			pass1Out:       "PASS\n",
			wantRC:         0,
			wantGoSub:      "test -p 1",
		},
	}

	for _, tc := range pkgsCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scriptPath := makeX11Repo(t, tc.e2eFiles...)
			repoDir := filepath.Dir(filepath.Dir(filepath.Dir(scriptPath)))
			if tc.goMod != "" {
				if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte(tc.goMod), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.withNativeDeps {
				ndDir := filepath.Join(repoDir, "internal", "nativedeps")
				if err := os.MkdirAll(ndDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(ndDir, "stub.go"), []byte("package nativedeps\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			pkgs := tc.pkgs
			if pkgs == "" {
				pkgs = "./e2e"
			}
			pkgs = strings.ReplaceAll(pkgs, "<REPO_ABS>", repoDir)
			pkgs = strings.ReplaceAll(pkgs, "<REPO_BASE>", filepath.Base(repoDir))
			goLog := filepath.Join(t.TempDir(), "go.log")
			cmdArgs := append([]string{scriptPath}, tc.args...)
			cmd := exec.CommandContext(t.Context(), "bash", cmdArgs...)
			env := []string{
				"PATH=" + stubDir + ":" + os.Getenv("PATH"),
				"TMPDIR=" + stubDir,
				"AMBI_X11_PKGS=" + pkgs,
				"AMBI_X11_OPENBOX=0",
				"GO_LOG=" + goLog,
				"MOCK_PASS1_OUT=" + tc.pass1Out,
			}
			env = append(env, tc.extraEnv...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.wantRC {
				t.Fatalf("x11-test.sh %v: err=%v want rc=%d\n%s", tc.args, err, tc.wantRC, out)
			}
			if tc.wantRC == 0 && strings.Contains(string(out), "missing required e2e suite") {
				t.Fatalf("non-e2e pattern unexpectedly triggered e2e guard:\n%s", out)
			}
			raw, _ := os.ReadFile(goLog)
			calls := string(raw)
			if tc.forbidGoRun && strings.Contains(calls, "test -p 1") {
				t.Fatalf("unexpected go test invocation for missing e2e suite:\n%s", calls)
			}
			if tc.wantGoSub != "" && !strings.Contains(calls, tc.wantGoSub) {
				t.Fatalf("go calls missing %q:\n%s", tc.wantGoSub, calls)
			}
		})
	}
}

func TestWaylandScriptLayeredE2E(t *testing.T) {
	t.Parallel()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	rawScript, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "linux", "wayland-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	helperSrc, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "lib", "linux-test-helpers.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const icdNeedle = "icds=(/usr/share/vulkan/icd.d/lvp*json)"
	if !strings.Contains(string(rawScript), icdNeedle) {
		t.Fatalf("wayland-test.sh missing expected ICD glob %q", icdNeedle)
	}

	fakeICDDir := t.TempDir()
	fakeICD := filepath.Join(fakeICDDir, "lvp_icd.json")
	if err := os.WriteFile(fakeICD, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patchedScript := strings.Replace(string(rawScript), icdNeedle, "icds=("+fakeICD+")", 1)

	stubDir := t.TempDir()
	writeScript(t, stubDir, "dpkg-query", `exit 0`)
	writeScript(t, stubDir, "vulkaninfo", `exit 0`)
	writeScript(t, stubDir, "wayland-info", `echo "interface: 'wp_fifo_manager_v1', version: 1, name: 1"`)
	writeScript(t, stubDir, "vkcube", `cat >&2 <<'EOF'
{mesa fake} wp_fifo_manager_v1#1.get_fifo(new id wp_fifo_v1#2)
{mesa fake} wp_fifo_v1#2.set_barrier()
{mesa fake} wp_fifo_v1#2.wait_barrier()
EOF
`)
	writeScript(t, stubDir, "timeout", `shift; exec "$@"`)
	writeScript(t, stubDir, "xvfb-run", `while [[ $# -gt 0 ]]; do
  case "$1" in
    -a) shift ;;
    -s) shift 2 ;;
    *) break ;;
  esac
done
exec "$@"
`)
	writeScript(t, stubDir, "weston", `if [[ ${1:-} == --version ]]; then
  echo "weston mock 14.0"
  exit 0
fi
scale=""
for arg in "$@"; do
  case "$arg" in
    --scale=*) scale="${arg#--scale=}" ;;
  esac
done
printf 'weston-scale=%s\n' "$scale" >>"$CALL_LOG"
exec "`+py+`" -c '
import os, signal, socket, sys, time
signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
p = os.path.join(os.environ["XDG_RUNTIME_DIR"], os.environ["WAYLAND_DISPLAY"])
if os.path.exists(p):
    os.unlink(p)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(p)
s.listen(1)
time.sleep(30)
' >/dev/null 2>&1
`)
	writeScript(t, stubDir, "go", `printf 'go %s\n' "$*" >>"$CALL_LOG"
if [[ $1 == build ]]; then
  out=""
  prev=""
  for a in "$@"; do
    if [[ $prev == -o ]]; then out=$a; fi
    prev=$a
  done
  cat >"$out" <<'EOF'
#!/usr/bin/env bash
printf 'frame-bench %s\n' "$*" >>"$CALL_LOG"
EOF
  chmod +x "$out"
  exit 0
fi
case "$*" in
  *"./e2e/"*)
    if [[ $* == *"^TestWaylandOutputScale$"* ]]; then
      printf '%s\n' '=== RUN   TestWaylandOutputScale' '--- PASS: TestWaylandOutputScale (0.01s)' 'PASS'
    else
      printf '%s' "${MOCK_E2E_OUT:-}"
    fi
    ;;
  *"TestWaylandCompositor"*)
    printf '%s\n' '--- PASS: TestWaylandCompositorClipboard (0.01s)' '--- PASS: TestWaylandCompositorCursorTheme (0.01s)' '--- PASS: TestWaylandCompositorGeometry (0.01s)' 'PASS'
    ;;
  *)
    printf '%s\n' '--- PASS: TestStub (0.01s)' 'PASS'
    ;;
esac
`)

	const helloPass = "    --- PASS: TestHelloInWindow/agent (0.01s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n--- PASS: TestHelloInWindow (0.02s)\nPASS\n"
	const idlePass = "    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline-alloc-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-redraw-control (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/threaded-alloc-control (0.01s)\n--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.06s)\n"
	const onfPass = "--- PASS: TestOnNextFrameInWindow (0.01s)\n"
	const wlOnfPass = "--- PASS: TestWaylandOnNextFrameInWindow (0.01s)\n"
	const wlBackpressurePass = "--- PASS: TestWaylandBackpressure (0.01s)\n"
	const wlDesktopPass = "--- PASS: TestWaylandDesktopServices (0.01s)\n"
	const wlTrayPass = "--- PASS: TestWaylandTrayPanelReopen (0.01s)\n"

	makeWaylandRepo := func(t *testing.T, withE2E bool, files []string, withBenchDir bool) string {
		t.Helper()
		repo := t.TempDir()
		if err := os.MkdirAll(filepath.Join(repo, "scripts", "linux"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "scripts", "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "linux", "wayland-test.sh"), []byte(patchedScript), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "lib", "linux-test-helpers.sh"), helperSrc, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "scripts", "linux", "wayland-frame-bench.py"), []byte("import os, sys\nwith open(os.environ['CALL_LOG'], 'a') as f:\n    f.write('bench-py ' + ' '.join(sys.argv[1:]) + '\\n')\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if withE2E {
			if err := os.MkdirAll(filepath.Join(repo, "e2e"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if err := os.WriteFile(filepath.Join(repo, "e2e", f), []byte("package e2e\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if withBenchDir {
				if err := os.MkdirAll(filepath.Join(repo, "e2e", "testdata", "wayland"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
		}
		return filepath.Join(repo, "scripts", "linux", "wayland-test.sh")
	}

	cases := []struct {
		name           string
		withE2E        bool
		e2eFiles       []string
		withBenchDir   bool
		e2eOut         string
		wantRC         int
		wantRun        string
		wantBench      bool
		wantScale2Test bool
	}{
		{
			name:    "no_e2e_dir_fails",
			withE2E: false,
			wantRC:  1,
		},
		{
			name:     "missing_idle_file_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go"},
			wantRC:   1,
		},
		{
			name:     "hello_missing_subtest_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			e2eOut:   "    --- PASS: TestHelloInWindow/agent (0.01s)\n" + idlePass + "PASS\n",
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc)$",
		},
		{
			name:     "hello_skip_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			e2eOut:   "    --- SKIP: TestHelloInWindow/agent (0.00s)\n    --- PASS: TestHelloInWindow/default-cold-start (0.01s)\n" + idlePass + "PASS\n",
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc)$",
		},
		{
			name:     "hello_deep_nested_skip_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			e2eOut:   "        --- SKIP: TestHelloInWindow/agent/sub (0.00s)\n" + helloPass + idlePass,
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc)$",
		},
		{
			name:     "hello_plus_idle_passes",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			e2eOut:   helloPass + idlePass,
			wantRC:   0,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc)$",
		},
		{
			name:     "hello_plus_idle_missing_subtest_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go"},
			e2eOut:   helloPass + "--- PASS: TestIdleWindowZeroFrameAndZeroAlloc (0.01s)\n    --- PASS: TestIdleWindowZeroFrameAndZeroAlloc/inline (0.01s)\n",
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc)$",
		},
		{
			name:           "wayland_linux_passes",
			withE2E:        true,
			e2eFiles:       []string{"hello_window_test.go", "idle_window_test.go", "wayland_linux_test.go"},
			e2eOut:         helloPass + idlePass + wlBackpressurePass + wlDesktopPass,
			wantRC:         0,
			wantRun:        "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc|Wayland(Backpressure|DesktopServices))$",
			wantScale2Test: true,
		},
		{
			name:     "wayland_linux_missing_desktop_services_pass_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go", "wayland_linux_test.go"},
			e2eOut:   helloPass + idlePass + wlBackpressurePass,
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc|Wayland(Backpressure|DesktopServices))$",
		},
		{
			name:     "wayland_tray_panel_passes",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go", "wayland_tray_panel_linux_test.go"},
			e2eOut:   helloPass + idlePass + wlTrayPass,
			wantRC:   0,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc|WaylandTrayPanelReopen)$",
		},
		{
			name:     "wayland_tray_panel_missing_pass_fails",
			withE2E:  true,
			e2eFiles: []string{"hello_window_test.go", "idle_window_test.go", "wayland_tray_panel_linux_test.go"},
			e2eOut:   helloPass + idlePass,
			wantRC:   1,
			wantRun:  "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc|WaylandTrayPanelReopen)$",
		},
		{
			name:           "all_layers_enabled",
			withE2E:        true,
			e2eFiles:       []string{"hello_window_test.go", "idle_window_test.go", "on_next_frame_test.go", "on_next_frame_wayland_test.go", "wayland_linux_test.go", "wayland_tray_panel_linux_test.go"},
			withBenchDir:   true,
			e2eOut:         helloPass + idlePass + onfPass + wlOnfPass + wlBackpressurePass + wlDesktopPass + wlTrayPass,
			wantRC:         0,
			wantRun:        "^Test(HelloInWindow|IdleWindowZeroFrameAndZeroAlloc|OnNextFrameInWindow|WaylandOnNextFrameInWindow|Wayland(Backpressure|DesktopServices)|WaylandTrayPanelReopen)$",
			wantBench:      true,
			wantScale2Test: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scriptPath := makeWaylandRepo(t, tc.withE2E, tc.e2eFiles, tc.withBenchDir)
			callLog := filepath.Join(t.TempDir(), "calls.log")
			// Keep TMPDIR short so macOS AF_UNIX socket paths stay under 104 bytes.
			runGateScript(t, stubDir, scriptPath, tc.wantRC,
				"TMPDIR=/tmp",
				"MESA_VK_WSI_DEBUG=none",
				"CALL_LOG="+callLog,
				"MOCK_E2E_OUT="+tc.e2eOut,
			)
			raw, _ := os.ReadFile(callLog)
			calls := string(raw)
			if tc.wantRun != "" {
				if !strings.Contains(calls, "-run "+tc.wantRun+" ./e2e/") {
					t.Fatalf("missing expected -run %q in calls:\n%s", tc.wantRun, calls)
				}
			} else if strings.Contains(calls, "./e2e/") {
				t.Fatalf("unexpected ./e2e/ run when e2e dir absent:\n%s", calls)
			}
			if got := strings.Contains(calls, "./e2e/testdata/wayland"); got != tc.wantBench {
				t.Fatalf("frame-bench=%v want %v\ncalls:\n%s", got, tc.wantBench, calls)
			}
			if got := strings.Contains(calls, "weston-scale=2") && strings.Contains(calls, "^TestWaylandOutputScale$"); got != tc.wantScale2Test {
				t.Fatalf("scale2 output test=%v want %v\ncalls:\n%s", got, tc.wantScale2Test, calls)
			}
		})
	}
}
