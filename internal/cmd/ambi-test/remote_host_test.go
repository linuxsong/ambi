package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

func TestRemoteLinuxConfigValidationAndListJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Default values appear in list -json and env.
	var stdout, stderr bytes.Buffer
	rc := runCLI([]string{"list", "-json"}, []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
	}, dir, &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("list -json rc=%d stderr=%s", rc, stderr.String())
	}
	var listed listOutput
	if err := json.Unmarshal(stdout.Bytes(), &listed); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	for _, want := range []struct {
		key string
		val string
	}{
		{"AMBI_TEST_REMOTE_LINUX", DefaultRemoteLinux},
		{"AMBI_TEST_REMOTE_LINUX_ROOT", DefaultRemoteLinuxRoot},
		{"AMBI_TEST_REMOTE_LINUX_FALLBACK", DefaultRemoteLinuxFallback},
	} {
		got, ok := listed.Settings[want.key]
		if !ok || got != want.val {
			t.Errorf("list -json settings[%s] = (%q, %v), want %q", want.key, got, ok, want.val)
		}
	}

	// 2. Local config can set remote alias, and env empty override disables it.
	confPath := filepath.Join(dir, "test.conf")
	if err := os.WriteFile(confPath, []byte(strings.Join([]string{
		"AMBI_TEST_REMOTE_LINUX=ambi-vps",
		"AMBI_TEST_REMOTE_LINUX_ROOT=/srv/ambi-ci/",
		"AMBI_TEST_REMOTE_LINUX_FALLBACK=fail",
	}, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + confPath,
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
	})
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Get("AMBI_TEST_REMOTE_LINUX") != "ambi-vps" {
		t.Errorf("AMBI_TEST_REMOTE_LINUX = %q, want ambi-vps", cfg.Get("AMBI_TEST_REMOTE_LINUX"))
	}
	if cfg.Get("AMBI_TEST_REMOTE_LINUX_ROOT") != "/srv/ambi-ci" {
		t.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT = %q, want /srv/ambi-ci", cfg.Get("AMBI_TEST_REMOTE_LINUX_ROOT"))
	}
	if cfg.Get("AMBI_TEST_REMOTE_LINUX_FALLBACK") != "fail" {
		t.Errorf("AMBI_TEST_REMOTE_LINUX_FALLBACK = %q, want fail", cfg.Get("AMBI_TEST_REMOTE_LINUX_FALLBACK"))
	}

	cfgDisabled, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + dir,
		"AMBI_TEST_LOCAL_CONFIG=" + confPath,
		"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
		"AMBI_TEST_REMOTE_LINUX=",
	})
	if err != nil {
		t.Fatalf("LoadConfig with empty override failed: %v", err)
	}
	if cfgDisabled.Get("AMBI_TEST_REMOTE_LINUX") != "" {
		t.Fatalf("empty env override did not disable AMBI_TEST_REMOTE_LINUX: %q", cfgDisabled.Get("AMBI_TEST_REMOTE_LINUX"))
	}

	// 3. Invalid host aliases, unsafe roots, and invalid fallback values fail fast.
	badConfigs := []struct {
		name string
		env  string
	}{
		{"host_leading_dash", "AMBI_TEST_REMOTE_LINUX=-oProxyCommand=bad"},
		{"host_spaces", "AMBI_TEST_REMOTE_LINUX=ambi vps"},
		{"host_shell_meta", "AMBI_TEST_REMOTE_LINUX=ambi;vps"},
		{"root_slash", "AMBI_TEST_REMOTE_LINUX_ROOT=/"},
		{"root_relative", "AMBI_TEST_REMOTE_LINUX_ROOT=var/lib/ambi-ci"},
		{"root_dotdot", "AMBI_TEST_REMOTE_LINUX_ROOT=/var/lib/../tmp/ambi"},
		{"root_sys_var_lib", "AMBI_TEST_REMOTE_LINUX_ROOT=/var/lib"},
		{"root_sys_tmp", "AMBI_TEST_REMOTE_LINUX_ROOT=/tmp/"},
		{"root_quotes", "AMBI_TEST_REMOTE_LINUX_ROOT=/srv/'ambi'"},
		{"root_percent", "AMBI_TEST_REMOTE_LINUX_ROOT=/srv/ambi%s"},
		{"fallback_bogus", "AMBI_TEST_REMOTE_LINUX_FALLBACK=ignore"},
	}
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadConfig(DefaultManifest(), []string{
				"HOME=" + dir,
				"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
				"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
				tc.env,
			})
			if err == nil {
				t.Fatalf("expected LoadConfig to reject %s", tc.env)
			}
		})
	}

	// 4. ControlPath respects maxSSHControlPathBytes even when stateDir is deeply nested.
	shortState := filepath.Join(dir, "st")
	p1, d1, err := resolveSSHControlPath(shortState, "sess-1", "ambi-vps")
	if err != nil {
		t.Fatal(err)
	}
	if len(p1) > maxSSHControlPathBytes {
		t.Fatalf("short control path too long: %d > %d (%s)", len(p1), maxSSHControlPathBytes, p1)
	}
	if d1 != "" {
		_ = os.RemoveAll(d1)
	}

	deepState := filepath.Join(dir, strings.Repeat("deepdir/", 15), "state")
	p2, d2, err := resolveSSHControlPath(deepState, "sess-2", "ambi-vps")
	if err != nil {
		t.Fatal(err)
	}
	if len(p2) > maxSSHControlPathBytes {
		t.Fatalf("fallback control path exceeded %d bytes: %d (%s)", maxSSHControlPathBytes, len(p2), p2)
	}
	if d2 != "" {
		_ = os.RemoveAll(d2)
	}
}

func TestRemoteLinuxNativeLayerAndGUIOverride(t *testing.T) {
	t.Parallel()
	nativeCases := []struct {
		file string
		want bool
	}{
		{"internal/nativedeps/manifest.go", true},
		{"cmd/ambi-dependencies/main.go", true},
		{"scripts/linux/gui.Dockerfile", true},
		{"scripts/linux/ime.Dockerfile", true},
		{"scripts/linux/container-test.sh", true},
		{"go.mod", true},
		{"go.sum", true},
		{"internal/platform/accesskit/adapter_darwin_arm64.go", true},
		{"internal/platform/accesskit/adapter_darwin_arm64_test.go", true},
		{"internal/platform/win32/direct_manipulation_zoom_windows_arm64.s", true},
		{"internal/platform/x11/window_linux.go", false},
		{"ui/button.go", false},
		{"docs/arch_arm64.md", false},
	}
	for _, tc := range nativeCases {
		got, _ := touchesLinuxNativeLayer(true, []string{tc.file})
		if got != tc.want {
			t.Errorf("touchesLinuxNativeLayer(%q) = %v, want %v", tc.file, got, tc.want)
		}
	}
	if got, _ := touchesLinuxNativeLayer(false, nil); !got {
		t.Errorf("touchesLinuxNativeLayer(no base) = false, want true")
	}

	dir := t.TempDir()
	loadCfg := func(extra ...string) *Config {
		env := append([]string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
			"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
			"AMBI_TEST_REMOTE_LINUX=ambi-vps",
		}, extra...)
		cfg, err := LoadConfig(DefaultManifest(), env)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}

	// Custom non-container command overrides remote offloading.
	rCustom, _ := NewRunner(DefaultManifest(), loadCfg("AMBI_TEST_GUI_LINUX=scripts/linux/custom.sh"), dir, io.Discard, io.Discard)
	planCustom := rCustom.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
	if !planCustom.enabled || planCustom.useRemote || !slices.Equal(planCustom.localDirectCmd, []string{"scripts/linux/custom.sh"}) {
		t.Fatalf("custom command plan = %+v, want local custom command", planCustom)
	}

	// Explicit --arch arm64 overrides remote offloading.
	rArm64, _ := NewRunner(DefaultManifest(), loadCfg("AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh --arch arm64 x11"), dir, io.Discard, io.Discard)
	planArm64 := rArm64.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
	if !planArm64.enabled || planArm64.useRemote {
		t.Fatalf("explicit --arch arm64 should stay local: %+v", planArm64)
	}

	// Empty AMBI_TEST_GUI_LINUX disables linux target completely.
	rEmpty, _ := NewRunner(DefaultManifest(), loadCfg("AMBI_TEST_GUI_LINUX="), dir, io.Discard, io.Discard)
	planEmpty := rEmpty.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
	if planEmpty.enabled {
		t.Fatalf("empty AMBI_TEST_GUI_LINUX must disable linux target: %+v", planEmpty)
	}

	// Non-native change enables remote only (no local arm64); native change adds local arm64.
	rRemote, _ := NewRunner(DefaultManifest(), loadCfg(), dir, io.Discard, io.Discard)
	planNonNative := rRemote.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/x11_linux_test.go"}, true, GUIPlan{})
	if !planNonNative.useRemote || planNonNative.addLocalArm64 || !slices.Equal(planNonNative.groups, []string{"x11"}) {
		t.Fatalf("non-native narrowed plan = %+v, want remote x11 only", planNonNative)
	}
	planNative := rRemote.resolveLinuxGUIPlan(dir, true, []string{"internal/nativedeps/manifest.go"}, true, GUIPlan{Hits: []GUIHit{{Target: "all"}}})
	if !planNative.useRemote || !planNative.addLocalArm64 || !slices.Equal(planNative.localArm64Cmd, []string{"scripts/linux/container-test.sh", "--arch", "arm64", "all"}) {
		t.Fatalf("native plan = %+v, want remote + local arm64", planNative)
	}
}

func TestRemoteLinuxGitSnapshotIncludesUntrackedAndCleanIndex(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix git shell helpers")
	}
	repo := initTestGitRepo(t)
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("*.ignored\n/third_party/wgpu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked_keep.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked_del.txt"), []byte("bye\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged_only.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-q", "-m", "setup files")

	// Modify tracked, delete tracked, stage a distinct change in real index,
	// add an untracked non-ignored file, and add ignored files.
	if err := os.WriteFile(filepath.Join(repo, "tracked_keep.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "tracked_del.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked_new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "skip.ignored"), []byte("ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "third_party", "wgpu"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "third_party", "wgpu", "lib.so"), []byte("so"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged_only.txt"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "staged_only.txt")
	cachedBefore := runGit("diff", "--cached", "--name-status")
	statusBefore := runGit("status", "--porcelain")

	treeHash, commitHash, err := createGitSnapshot(context.Background(), repo, "snap-sess")
	if err != nil {
		t.Fatalf("createGitSnapshot: %v", err)
	}
	if len(treeHash) != 40 || len(commitHash) != 40 {
		t.Fatalf("unexpected hashes tree=%q commit=%q", treeHash, commitHash)
	}

	// Real index and working tree must be untouched.
	if cachedAfter := runGit("diff", "--cached", "--name-status"); cachedAfter != cachedBefore {
		t.Fatalf("real git index mutated: before=%q after=%q", cachedBefore, cachedAfter)
	}
	if statusAfter := runGit("status", "--porcelain"); statusAfter != statusBefore {
		t.Fatalf("working tree status mutated: before=%q after=%q", statusBefore, statusAfter)
	}

	treeList := runGit("ls-tree", "-r", "--name-only", treeHash)
	files := strings.Split(treeList, "\n")
	if !slices.Contains(files, "untracked_new.go") {
		t.Fatalf("snapshot missing untracked non-ignored file: %v", files)
	}
	if slices.Contains(files, "tracked_del.txt") {
		t.Fatalf("snapshot retained deleted file: %v", files)
	}
	if slices.Contains(files, "skip.ignored") || slices.Contains(files, "third_party/wgpu/lib.so") {
		t.Fatalf("snapshot included ignored file: %v", files)
	}
	if got := runGit("show", commitHash+":tracked_keep.txt"); got != "v2" {
		t.Fatalf("snapshot tracked_keep.txt = %q, want v2", got)
	}

	// Also verify RuntimeMaxSec and Dockerfile digest calculation.
	if d := calcRemoteRuntimeMaxSec([]string{"all"}, 4*time.Hour); d != 8100*time.Second {
		t.Errorf("calcRemoteRuntimeMaxSec(all, 4h) = %s, want 8100s", d)
	}
	if d := calcRemoteRuntimeMaxSec([]string{"all"}, 20*time.Minute); d != 20*time.Minute {
		t.Errorf("calcRemoteRuntimeMaxSec(all, 20m) = %s, want 20m", d)
	}
	if d := calcRemoteRuntimeMaxSec([]string{"all", "wpe"}, 0); d != 9300*time.Second {
		t.Errorf("calcRemoteRuntimeMaxSec(all+wpe, 0) = %s, want 9300s", d)
	}
}

type fakeRemoteEnv struct {
	t           *testing.T
	repo        string
	stateDir    string
	remoteRoot  string
	mockBin     string
	remoteBin   string
	controlDir  string
	sshCallsLog string
	dockerLog   string
	startedLog  string
	stoppedLog  string
	ctlExitLog  string
	imagesFile  string
	sweepScript string
	meminfoFile string
	behavior    string
}

func newFakeRemoteEnv(t *testing.T) *fakeRemoteEnv {
	t.Helper()
	repo := initTestGitRepo(t)
	base := t.TempDir()
	stateDir := filepath.Join(base, "state")
	remoteRoot := filepath.Join(base, "remote-root")
	mockBin := filepath.Join(base, "mock-bin")
	remoteBin := filepath.Join(remoteRoot, "mock-bin")
	controlDir := filepath.Join(base, "ctl")

	for _, d := range []string{
		stateDir,
		remoteRoot,
		filepath.Join(remoteRoot, "bin"),
		filepath.Join(remoteRoot, "work"),
		filepath.Join(remoteRoot, "runs"),
		filepath.Join(remoteRoot, "sessions"),
		filepath.Join(remoteRoot, "deps-cache"),
		filepath.Join(remoteRoot, "units"),
		mockBin,
		remoteBin,
		controlDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	bareRepo := filepath.Join(remoteRoot, "repo.git")
	if out, err := exec.Command("git", "init", "--bare", "-q", bareRepo).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, out)
	}

	// Seed repo with Dockerfiles and container-test.sh so snapshots contain them.
	writeRepo := func(rel, body string, mode os.FileMode) {
		p := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	writeRepo("scripts/linux/gui.Dockerfile", "FROM ubuntu:24.04\n", 0o644)
	writeRepo("scripts/linux/ime.Dockerfile", "ARG BASE\nFROM ${BASE}\n", 0o644)
	writeRepo("scripts/linux/container-test.sh", `#!/usr/bin/env bash
set -eu
echo "container-test: args=$* unattended=${AMBI_TEST_UNATTENDED:-} session=${AMBI_TEST_SESSION:-} wpe_img=${AMBI_LINUX_WPE_IMAGE:-}"
echo "verbose compiler line not in summary"
groups_only=()
skip_next=0
for a in "$@"; do
  if (( skip_next )); then skip_next=0; continue; fi
  case "$a" in
    --arch) skip_next=1 ;;
    --arch=*) ;;
    *) groups_only+=("$a") ;;
  esac
done
if [[ " $* " == *" prepare "* ]]; then
  for img in $(cat "$MOCK_WANT_IMAGES_FILE" 2>/dev/null || true); do
    echo "$img" >> "$MOCK_IMAGES_FILE"
  done
  if [[ ${MOCK_PREPARE_FAIL:-0} == 1 ]]; then
    echo "container-test: docker build failed" >&2
    exit 1
  fi
  echo "container-test: images ready"
  exit 0
fi
if [[ -f "${MOCK_BEHAVIOR_FILE:-}" ]]; then
  beh=$(cat "$MOCK_BEHAVIOR_FILE")
  case "$beh" in
    fail1)
      echo "container-test: ${groups_only[*]} started (timeout 1500s)"
      echo "--- FAIL: TestWindowFocus (0.12s)"
      echo "FAIL"
      echo "container-test: ${groups_only[*]} failed in 1s (status 1)" >&2
      exit 1
      ;;
    fail2)
      echo "container-test: wpe skipped (status 2)" >&2
      exit 2
      ;;
  esac
fi
echo "container-test: ${groups_only[*]} started (timeout 1500s)"
echo "container-test: ${groups_only[*]} passed in 1s"
exit 0
`, 0o755)
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "add container scripts"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// Create base branch before feature modifications.
	if out, err := exec.Command("git", "-C", repo, "branch", "base").CombinedOutput(); err != nil {
		t.Fatalf("git branch base: %v\n%s", err, out)
	}

	env := &fakeRemoteEnv{
		t:           t,
		repo:        repo,
		stateDir:    stateDir,
		remoteRoot:  remoteRoot,
		mockBin:     mockBin,
		remoteBin:   remoteBin,
		controlDir:  controlDir,
		sshCallsLog: filepath.Join(controlDir, "ssh_calls.log"),
		dockerLog:   filepath.Join(controlDir, "docker.log"),
		startedLog:  filepath.Join(controlDir, "units_started.log"),
		stoppedLog:  filepath.Join(controlDir, "units_stopped.log"),
		ctlExitLog:  filepath.Join(controlDir, "ctl_exit.log"),
		imagesFile:  filepath.Join(remoteRoot, "mock_images.txt"),
		sweepScript: filepath.Join(remoteRoot, "bin", "ambi-ci-sweep.sh"),
		meminfoFile: filepath.Join(remoteRoot, "proc_meminfo"),
		behavior:    filepath.Join(controlDir, "behavior"),
	}

	// Default sufficient RAM + swap.
	if err := os.WriteFile(env.meminfoFile, []byte("MemTotal:        4096000 kB\nMemAvailable:    3072000 kB\nSwapTotal:       8388608 kB\nSwapFree:        8388608 kB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.behavior, []byte("pass"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Populate default pre-built images matching repo Dockerfiles.
	imgs, err := computeLinuxDockerfileDigests(context.Background(), repo, "", []string{"all"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteRoot, "want_images.txt"), []byte(strings.Join(imgs, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.imagesFile, []byte(strings.Join(imgs, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default clean sweep script.
	env.setSweepScript(`#!/usr/bin/env bash
echo "[2026-12-11T00:00:00Z] sweep: summary stale_units=0 orphan_containers=0 expired_runs=0 expired_refs=0 pruned_images=0 trimmed_volumes=0 disk_avail_mib=20000"
`)

	// Mock remote tools: flock, docker, systemd-run, systemctl.
	writeFile := func(path, body string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(filepath.Join(remoteBin, "flock"), `#!/usr/bin/env bash
exit 0
`, 0o755)

	writeFile(filepath.Join(remoteBin, "docker"), fmt.Sprintf(`#!/usr/bin/env bash
set -eu
printf '%%s\n' "$*" >> %q
if [[ ${MOCK_DOCKER_FAIL:-0} == 1 ]]; then
  exit 1
fi
case "${1:-}" in
  info)
    echo 4194304000
    ;;
  ps)
    if [[ -f %q ]]; then
      cat %q
    fi
    ;;
  rm)
    if [[ -f %q ]]; then
      : > %q
    fi
    ;;
  image)
    if [[ ${2:-} == inspect ]]; then
      img=$3
      grep -Fxq -- "$img" %q
    fi
    ;;
esac
`, env.dockerLog, filepath.Join(controlDir, "containers.txt"), filepath.Join(controlDir, "containers.txt"), filepath.Join(controlDir, "containers.txt"), filepath.Join(controlDir, "containers.txt"), env.imagesFile), 0o755)

	writeFile(filepath.Join(remoteBin, "systemd-run"), fmt.Sprintf(`#!/usr/bin/env bash
set -eu
STARTED_LOG=%q
UNITS_ROOT=%q
BEH_FILE=%q
CONTAINERS_FILE=%q
REMOTE_ROOT=%q

if [[ ${1:-} == --user ]]; then shift; fi
raw_args="$*"
unit=""
exec_stop_post=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --unit=*) unit=${1#--unit=}; shift ;;
    --collect) shift ;;
    --uid=*) shift ;;
    -p)
      prop=$2
      case "$prop" in
        ExecStopPost=-/bin/sh\ -c\ *)
          exec_stop_post=${prop#ExecStopPost=-/bin/sh -c }
          ;;
        ExecStopPost=*)
          if [[ $prop == *%%* ]]; then
            echo "unexpected percent specifier in ExecStopPost: $prop" >&2
            exit 99
          fi
          ;;
      esac
      shift 2
      ;;
    --) shift; break ;;
    *) break ;;
  esac
done
if [[ -z $unit ]]; then
  echo "missing --unit" >&2
  exit 1
fi
unit_dir="$UNITS_ROOT/$unit"
mkdir -p "$unit_dir"
printf '%%s\n' "$*" > "$unit_dir/cmd"
printf '%%s\n' "$raw_args" > "$unit_dir/raw_args"
printf '%%s\n' "$exec_stop_post" > "$unit_dir/stop_post"

beh=$(cat "$BEH_FILE" 2>/dev/null || echo pass)
case "$beh" in
  hold_until_stopped)
    echo "active" > "$unit_dir/state"
    echo "c-live-1" > "$CONTAINERS_FILE"
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  timeout)
    echo "failed" > "$unit_dir/state"
    echo "timeout" > "$unit_dir/result"
    echo "143" > "$unit_dir/exec_status"
    runs_sub=$(printf '%%s\n' "$*" | grep -oE "$REMOTE_ROOT/runs/[A-Za-z0-9._-]+" | head -n1 || true)
    if [[ -n $runs_sub ]]; then
      mkdir -p "$runs_sub"
      : > "$runs_sub/lock.acquired"
    fi
    SERVICE_RESULT=timeout EXIT_CODE=killed EXIT_STATUS=143 eval "/bin/sh -c $exec_stop_post" >/dev/null 2>&1 || true
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  oom)
    echo "failed" > "$unit_dir/state"
    echo "oom-kill" > "$unit_dir/result"
    echo "9" > "$unit_dir/exec_status"
    SERVICE_RESULT=oom-kill EXIT_CODE=killed EXIT_STATUS=9 eval "/bin/sh -c $exec_stop_post" >/dev/null 2>&1 || true
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  lock_timeout)
    echo "failed" > "$unit_dir/state"
    echo "exit-code" > "$unit_dir/result"
    echo "75" > "$unit_dir/exec_status"
    runs_sub=$(printf '%%s\n' "$*" | grep -oE "$REMOTE_ROOT/runs/[A-Za-z0-9._-]+" | head -n1 || true)
    if [[ -n $runs_sub ]]; then
      : > "$runs_sub/lock.timeout"
    fi
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  disconnect_then_pass)
    echo "active" > "$unit_dir/state"
    echo "disconnect_then_pass" > "$unit_dir/pending_action"
    "$@" > "$unit_dir/out.log" 2>&1 || true
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  step_log)
    echo "active" > "$unit_dir/state"
    echo "step_log" > "$unit_dir/pending_action"
    runs_sub=$(printf '%%s\n' "$*" | grep -oE "$REMOTE_ROOT/runs/[A-Za-z0-9._-]+" | head -n1 || true)
    echo "$runs_sub/linux-gui.log" > "$unit_dir/log_file"
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    exit 0
    ;;
  *)
    printf '%%s %%s\n' "$unit" "$*" >> "$STARTED_LOG"
    if [[ $1 == /bin/bash && $2 == -c ]]; then
      inner=$3
      rc=0
      /bin/bash -c "$inner" >> "$unit_dir/stdout.log" 2>&1 || rc=$?
      log_target=$(grep -oE "$REMOTE_ROOT/runs/[A-Za-z0-9._-]+/(linux-gui|prepare)\.log" <<<"$inner" | head -n1 || true)
      if [[ -z $log_target ]]; then
        runs_sub=$(grep -oE "$REMOTE_ROOT/runs/[A-Za-z0-9._-]+" <<<"$inner" | head -n1 || true)
        if [[ $unit == *-linux-gui.service ]]; then
          log_target="$runs_sub/prepare.log"
        else
          log_target="$runs_sub/linux-gui.log"
        fi
      fi
      cat "$unit_dir/stdout.log" >> "$log_target"
      if [[ -f "${MOCK_CONTROL_DIR:-}/delete_log" ]]; then
        rm -f "$log_target"
      fi
      if (( rc == 0 )); then
        echo "inactive" > "$unit_dir/state"
        echo "success" > "$unit_dir/result"
        echo "0" > "$unit_dir/exec_status"
        SERVICE_RESULT=success EXIT_CODE=exited EXIT_STATUS=0 eval "/bin/sh -c $exec_stop_post" >/dev/null 2>&1 || true
      else
        echo "failed" > "$unit_dir/state"
        echo "exit-code" > "$unit_dir/result"
        echo "$rc" > "$unit_dir/exec_status"
        SERVICE_RESULT=exit-code EXIT_CODE=exited EXIT_STATUS=$rc eval "/bin/sh -c $exec_stop_post" >/dev/null 2>&1 || true
      fi
    fi
    ;;
esac
`, env.startedLog, filepath.Join(remoteRoot, "units"), env.behavior, filepath.Join(controlDir, "containers.txt"), remoteRoot), 0o755)

	writeFile(filepath.Join(remoteBin, "systemctl"), fmt.Sprintf(`#!/usr/bin/env bash
set -eu
if [[ ${1:-} == --user ]]; then shift; fi
sub=${1:-}
shift || true
case "$sub" in
  list-units)
    exit 0
    ;;
  show)
    unit=""
    for a in "$@"; do
      case "$a" in
        -p) ;;
        LoadState*|ActiveState*) ;;
        *) unit=$a ;;
      esac
    done
    # Last argument is unit name
    for unit in "$@"; do :; done
    unit_dir=%q/"$unit"
    if [[ ! -d $unit_dir ]]; then
      echo "LoadState=not-found"
      echo "ActiveState=inactive"
      echo "SubState=dead"
      echo "Result=success"
      echo "ExecMainCode=exited"
      echo "ExecMainStatus=0"
      exit 0
    fi
    st=$(cat "$unit_dir/state" 2>/dev/null || echo inactive)
    res=$(cat "$unit_dir/result" 2>/dev/null || echo success)
    code=$(cat "$unit_dir/exec_status" 2>/dev/null || echo 0)
    if [[ -f "$unit_dir/pending_action" ]]; then
      act=$(cat "$unit_dir/pending_action")
      if [[ ! -f "$unit_dir/polled_once" ]]; then
        : > "$unit_dir/polled_once"
        if [[ $act == step_log ]]; then
          log_f=$(cat "$unit_dir/log_file")
          echo "container-test: x11 started (timeout 1500s)" >> "$log_f"
        fi
      else
        st=inactive
        res=success
        code=0
        echo "$st" > "$unit_dir/state"
        if [[ $act == step_log ]]; then
          log_f=$(cat "$unit_dir/log_file")
          echo "verbose post line" >> "$log_f"
          echo "container-test: x11 passed in 1s" >> "$log_f"
          runs_dir=$(dirname "$log_f")
          echo 0 > "$runs_dir/rc"
          printf 'SERVICE_RESULT=success\nEXIT_CODE=exited\nEXIT_STATUS=0\n' > "$runs_dir/systemd.result"
        fi
      fi
    fi
    echo "LoadState=loaded"
    echo "ActiveState=$st"
    echo "SubState=running"
    echo "Result=$res"
    echo "ExecMainCode=exited"
    echo "ExecMainStatus=$code"
    ;;
  stop)
    for u in "$@"; do
      printf '%%s\n' "$u" >> %q
      unit_dir=%q/"$u"
      if [[ -d $unit_dir ]]; then
        echo "inactive" > "$unit_dir/state"
        stop_post=$(cat "$unit_dir/stop_post" 2>/dev/null || true)
        if [[ -n $stop_post ]]; then
          SERVICE_RESULT=killed EXIT_CODE=killed EXIT_STATUS=15 eval "/bin/sh -c $stop_post" >/dev/null 2>&1 || true
        fi
      fi
    done
    ;;
  reset-failed)
    exit 0
    ;;
esac
`, filepath.Join(remoteRoot, "units"), env.stoppedLog, filepath.Join(remoteRoot, "units")), 0o755)

	// Mock ssh wrapper placed on PATH.
	writeFile(filepath.Join(mockBin, "ssh"), fmt.Sprintf(`#!/usr/bin/env bash
set -eu
printf '%%s\n' "$*" >> %q
is_exit=0
is_check=0
ctl_path=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    -O)
      if [[ ${2:-} == exit ]]; then is_exit=1; fi
      if [[ ${2:-} == check ]]; then is_check=1; fi
      shift 2
      ;;
    -o)
      opt=${2:-}
      case "$opt" in
        ControlPath=*) ctl_path=${opt#ControlPath=} ;;
      esac
      shift 2
      ;;
    -*)
      shift
      ;;
    *)
      break
      ;;
  esac
done

host=${1:-}
shift || true
if (( is_exit )); then
  printf '%%s\n' "$host:$ctl_path" >> %q
  if [[ -n $ctl_path ]]; then rm -f "$ctl_path"; fi
  exit 0
fi
if (( is_check )); then
  if [[ -n $ctl_path && -f $ctl_path ]]; then exit 0; fi
  exit 255
fi

# Simulate connection failures controlled via files in controlDir.
if [[ -f %q ]]; then
  exit 255
fi
fail_count_file=%q
if [[ -f $fail_count_file ]]; then
  cnt=$(cat "$fail_count_file")
  if (( cnt > 0 )); then
    echo $((cnt - 1)) > "$fail_count_file"
    exit 255
  fi
fi

# Intercept git-receive-pack from real git push.
cmd_str=${1:-}
if [[ $cmd_str == git-receive-pack* ]]; then
  exec git-receive-pack %q
fi

export PATH=%q:"$PATH"
export MOCK_CONTROL_DIR=%q
export AMBI_PROC_MEMINFO=%q
export MOCK_BEHAVIOR_FILE=%q
export MOCK_IMAGES_FILE=%q
export MOCK_WANT_IMAGES_FILE=%q
if [[ -f %q ]]; then
  export MOCK_PREPARE_FAIL=1
fi
if [[ -f %q ]]; then
  export MOCK_DOCKER_FAIL=1
fi

if [[ -f "${MOCK_CONTROL_DIR}/chunk_truncate" && $cmd_str == *"CHUNK_LEN_MISMATCH:"* ]]; then
  (dd bs=1 count=1 2>/dev/null; cat >/dev/null) | bash -c "$cmd_str"
  exit $?
fi

# Fail poll or gzip log fetch requests when counters > 0.
poll_fail_file=%q
gzip_fail_file=%q
if [[ -f $poll_fail_file || -f $gzip_fail_file ]]; then
  stdin_tmp=$(mktemp)
  cat > "$stdin_tmp"
  if [[ -f $poll_fail_file ]] && grep -q "__AMBI_STATE_BEGIN__" "$stdin_tmp"; then
    cnt=$(cat "$poll_fail_file")
    if (( cnt > 0 )); then
      echo $((cnt - 1)) > "$poll_fail_file"
      rm -f "$stdin_tmp"
      exit 255
    fi
  fi
  if [[ -f $gzip_fail_file ]] && grep -q "gzip -c" "$stdin_tmp"; then
    cnt=$(cat "$gzip_fail_file")
    if (( cnt > 0 )); then
      echo $((cnt - 1)) > "$gzip_fail_file"
      rm -f "$stdin_tmp"
      exit 255
    fi
  fi
  exec bash -c "$cmd_str" < "$stdin_tmp"
fi

exec bash -c "$cmd_str"
`, env.sshCallsLog, env.ctlExitLog, filepath.Join(controlDir, "ssh_down"), filepath.Join(controlDir, "ssh_fail_count"),
		bareRepo, remoteBin, controlDir, env.meminfoFile, env.behavior, env.imagesFile, filepath.Join(remoteRoot, "want_images.txt"),
		filepath.Join(controlDir, "prepare_fail"), filepath.Join(controlDir, "docker_fail"), filepath.Join(controlDir, "poll_fail_count"), filepath.Join(controlDir, "gzip_fail_count")), 0o755)

	return env
}

func (e *fakeRemoteEnv) setSweepScript(body string) {
	e.t.Helper()
	if err := os.WriteFile(e.sweepScript, []byte(body), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *fakeRemoteEnv) commitFile(rel, body string) {
	e.t.Helper()
	p := filepath.Join(e.repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-q", "-m", "touch " + rel}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = e.repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			e.t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func (e *fakeRemoteEnv) newRunner(extraEnv ...string) (*Runner, *bytes.Buffer) {
	e.t.Helper()
	env := append([]string{
		"HOME=" + e.stateDir,
		"PATH=" + e.mockBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(e.stateDir, "none"),
		"AMBI_TEST_STATE_DIR=" + e.stateDir,
		"AMBI_TEST_BASE=base",
		"AMBI_TEST_LOCK_FILE=" + filepath.Join(e.stateDir, "gui.lock"),
		"AMBI_TEST_LOCK_WAIT=0",
		"AMBI_TEST_REMOTE_LINUX=ambi-vps",
		"AMBI_TEST_REMOTE_LINUX_ROOT=" + e.remoteRoot,
		"AMBI_TEST_REMOTE_LINUX_FALLBACK=local",
		"AMBI_TEST_GUI_DARWIN=echo darwin-ok",
		"AMBI_TEST_GUI_WINDOWS=echo win-ok",
	}, extraEnv...)
	cfg, err := LoadConfig(DefaultManifest(), env)
	if err != nil {
		e.t.Fatalf("LoadConfig: %v", err)
	}
	var buf bytes.Buffer
	r, err := NewRunner(DefaultManifest(), cfg, e.repo, &buf, &buf)
	if err != nil {
		e.t.Fatalf("NewRunner: %v", err)
	}
	r.OS = "darwin"
	r.remoteHooks = &remoteLinuxHooks{
		sshBin:              filepath.Join(e.mockBin, "ssh"),
		pollInterval:        10 * time.Millisecond,
		reconnectMaxBackoff: 30 * time.Millisecond,
		reconnectGrace:      5 * time.Second,
		actionTimeout:       10 * time.Second,
		stopTimeout:         5 * time.Second,
	}
	return r, &buf
}

func latestLogDir(t *testing.T, stateDir string) string {
	t.Helper()
	logsRoot := filepath.Join(stateDir, "logs")
	entries, err := os.ReadDir(logsRoot)
	if err != nil || len(entries) == 0 {
		t.Fatalf("missing log dirs under %s: err=%v", logsRoot, err)
	}
	var latestPath string
	var latestTime time.Time
	for _, ent := range entries {
		info, err := ent.Info()
		if err != nil {
			continue
		}
		if latestPath == "" || !info.ModTime().Before(latestTime) {
			latestTime = info.ModTime()
			latestPath = filepath.Join(logsRoot, ent.Name())
		}
	}
	return latestPath
}

func TestRemoteLinuxFullPassPreSweepLeftoversAndLogFetch(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	// Add untracked non-ignored file to confirm snapshot carries it to remote worktree.
	if err := os.WriteFile(filepath.Join(env.repo, "untracked_remote_check.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.setSweepScript(`#!/usr/bin/env bash
echo "[2026-12-11T00:00:00Z] sweep: stopped stale unit ambi-test-old-linux-gui.service (user, session=old, age=900s)"
echo "[2026-12-11T00:00:00Z] sweep: removed orphan container ambi-gui-x11-old (cid1, session=old, state=exited)"
echo "[2026-12-11T00:00:00Z] sweep: summary stale_units=1 orphan_containers=1 expired_runs=0 expired_refs=0 pruned_images=0 trimmed_volumes=0 disk_avail_mib=20000"
`)

	r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r.ProbeHost = func(h Host) (bool, string) {
		if h == HostLinux {
			t.Fatalf("non-native remote run must NOT probe local colima HostLinux")
		}
		return true, ""
	}
	r.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		fmt.Fprintf(w, "local-ran %v\n", argv)
		return 0
	}

	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("RunTier rc=%d, want 0\n%s", rc, out.String())
	}

	logDir := latestLogDir(t, env.stateDir)
	fullLog, err := os.ReadFile(filepath.Join(logDir, "linux-gui.log"))
	if err != nil {
		t.Fatalf("missing pulled linux-gui.log: %v", err)
	}
	if !strings.Contains(string(fullLog), "verbose compiler line not in summary") ||
		!strings.Contains(string(fullLog), "container-test: x11 passed") ||
		!strings.Contains(string(fullLog), "args=--arch amd64 x11") {
		t.Fatalf("linux-gui.log missing expected content:\n%s", string(fullLog))
	}

	// Summary and step output must report leftovers, summary lines, and remote tree hash.
	gotOut := out.String()
	if !strings.Contains(gotOut, "遗留") || !strings.Contains(gotOut, "container-test: x11 passed") {
		t.Fatalf("output missing leftover notice or summary line:\n%s", gotOut)
	}
	envTxt, err := os.ReadFile(filepath.Join(logDir, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envTxt), "remote_linux_host=ambi-vps") ||
		!strings.Contains(string(envTxt), "remote_linux_arch=amd64") ||
		!strings.Contains(string(envTxt), "remote_linux_tree=") ||
		!strings.Contains(string(envTxt), "remote_linux_sweep=遗留") {
		t.Fatalf("env.txt missing remote metadata:\n%s", string(envTxt))
	}

	// Verify SSH options and ControlMaster exit cleanup.
	sshCalls, _ := os.ReadFile(env.sshCallsLog)
	for _, wantOpt := range []string{
		"-o BatchMode=yes",
		"-o ConnectTimeout=30",
		"-o ServerAliveInterval=15",
		"-o ServerAliveCountMax=4",
		"-o ControlMaster=auto",
		"-o ControlPersist=600",
		"-o ControlPath=",
	} {
		if !strings.Contains(string(sshCalls), wantOpt) {
			t.Fatalf("ssh calls missing required option %q:\n%s", wantOpt, string(sshCalls))
		}
	}
	if ctlExits, _ := os.ReadFile(env.ctlExitLog); len(bytes.TrimSpace(ctlExits)) == 0 {
		t.Fatalf("ControlMaster exit was never called")
	}

	// Verify remote worktree got the untracked file.
	wtFiles, _ := filepath.Glob(filepath.Join(env.remoteRoot, "work", "*", "untracked_remote_check.txt"))
	if len(wtFiles) != 1 {
		t.Fatalf("untracked file not checked out in remote worktree: %v", wtFiles)
	}
}

func TestRemoteLinuxDisconnectReconnectAndGraceExpiry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")

	// A. Transient disconnect during polling recovers on reconnect without fallback.
	if err := os.WriteFile(filepath.Join(env.controlDir, "poll_fail_count"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1, out1 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r1.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	localRan := false
	r1.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			localRan = true
		}
		return 0
	}
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("reconnect pass rc=%d, want 0\n%s", rc, out1.String())
	}
	if localRan {
		t.Fatalf("transient disconnect that recovered must not trigger local fallback")
	}
	logDir1 := latestLogDir(t, env.stateDir)
	if _, err := os.Stat(filepath.Join(logDir1, "linux-gui.log")); err != nil {
		t.Fatalf("missing pulled linux-gui.log after reconnect: %v", err)
	}

	// B. Prolonged disconnect past RuntimeMaxSec + grace triggers infra fail and local fallback.
	if err := os.WriteFile(env.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.controlDir, "poll_fail_count"), []byte("999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2WithShort, outShort := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_STEP_TIMEOUT=15s")
	r2WithShort.remoteHooks.reconnectGrace = 20 * time.Millisecond
	var clkMu sync.Mutex
	curTime := time.Now().Add(time.Minute).UTC()
	r2WithShort.Now = func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		curTime = curTime.Add(8 * time.Second)
		return curTime
	}
	r2WithShort.ProbeHost = func(Host) (bool, string) { return true, "" }
	var fallbackCalls [][]string
	r2WithShort.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			fallbackCalls = append(fallbackCalls, slices.Clone(argv))
			fmt.Fprintln(w, "local-fallback-ran")
		}
		return 0
	}
	if rc := r2WithShort.RunTier("stage"); rc != 0 {
		t.Fatalf("grace expiry fallback rc=%d, want 0\n%s", rc, outShort.String())
	}
	if len(fallbackCalls) != 1 || !slices.Equal(fallbackCalls[0], []string{"scripts/linux/container-test.sh", "x11"}) {
		t.Fatalf("fallbackCalls = %v, want local container-test.sh x11", fallbackCalls)
	}
	if !strings.Contains(outShort.String(), "已回退") {
		t.Fatalf("missing 已回退 label:\n%s", outShort.String())
	}
	envTxt2, _ := os.ReadFile(filepath.Join(latestLogDir(t, env.stateDir), "env.txt"))
	if !strings.Contains(string(envTxt2), "remote_linux_fallback=已回退") {
		t.Fatalf("env.txt missing 已回退:\n%s", string(envTxt2))
	}
}

func TestRemoteLinuxConnectFailureFallbackLocalAndFail(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(env.controlDir, "ssh_down"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. FALLBACK=local falls back to colima and annotates 已回退.
	r1, out1 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	r1.ProbeHost = func(Host) (bool, string) { return true, "" }
	var localArgs [][]string
	r1.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			localArgs = append(localArgs, slices.Clone(argv))
			fmt.Fprintln(w, "colima fallback pass")
		}
		return 0
	}
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("fallback=local rc=%d, want 0\n%s", rc, out1.String())
	}
	if len(localArgs) != 1 || !slices.Equal(localArgs[0], []string{"scripts/linux/container-test.sh", "x11"}) {
		t.Fatalf("fallback local args = %v, want [scripts/linux/container-test.sh x11]", localArgs)
	}
	if !strings.Contains(out1.String(), "已回退") {
		t.Fatalf("output missing 已回退:\n%s", out1.String())
	}
	envTxt1, _ := os.ReadFile(filepath.Join(latestLogDir(t, env.stateDir), "env.txt"))
	if !strings.Contains(string(envTxt1), "remote_linux_fallback=已回退") {
		t.Fatalf("env.txt missing 已回退:\n%s", string(envTxt1))
	}

	// 2. FALLBACK=fail skips local fallback and exits 2 (attention).
	r2, out2 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=fail")
	r2.ProbeHost = func(h Host) (bool, string) {
		if h == HostLinux {
			t.Fatalf("fallback=fail must not probe local HostLinux")
		}
		return true, ""
	}
	r2.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			t.Fatalf("fallback=fail must not run local container-test.sh")
		}
		return 0
	}
	if rc := r2.RunTier("stage"); rc != 2 {
		t.Fatalf("fallback=fail rc=%d, want 2 (attention)\n%s", rc, out2.String())
	}
	if !strings.Contains(out2.String(), "AMBI_TEST_REMOTE_LINUX_FALLBACK=fail") {
		t.Fatalf("fallback=fail notice missing:\n%s", out2.String())
	}

	// 3. Remote lock timeout also triggers infra failure fallback.
	_ = os.Remove(filepath.Join(env.controlDir, "ssh_down"))
	if err := os.WriteFile(env.behavior, []byte("lock_timeout"), 0o644); err != nil {
		t.Fatal(err)
	}
	r3, out3 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	r3.ProbeHost = func(Host) (bool, string) { return true, "" }
	localArgs = nil
	r3.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			localArgs = append(localArgs, slices.Clone(argv))
		}
		return 0
	}
	if rc := r3.RunTier("stage"); rc != 0 || len(localArgs) != 1 || !strings.Contains(out3.String(), "已回退") {
		t.Fatalf("lock_timeout fallback rc=%d localArgs=%v\n%s", rc, localArgs, out3.String())
	}
}

func TestRemoteLinuxTestFailureTimeoutOOMNoFallback(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")

	cases := []struct {
		name     string
		behavior string
		wantRC   int
		wantText string
	}{
		{"test_fail_rc1", "fail1", 1, "reproduce on remote (ambi-vps)"},
		{"timeout", "timeout", 1, "超时"},
		{"oom", "oom", 1, "OOM"},
		{"attention_rc2", "fail2", 2, "need attention"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(env.behavior, []byte(tc.behavior), 0o644); err != nil {
				t.Fatal(err)
			}
			r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
			r.ProbeHost = func(h Host) (bool, string) {
				if h == HostLinux {
					t.Fatalf("%s must not probe or fallback to local colima", tc.name)
				}
				return true, ""
			}
			r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
				if filepath.Base(argv[0]) == "container-test.sh" {
					t.Fatalf("%s must not run local container-test.sh", tc.name)
				}
				return 0
			}
			rc := r.RunTier("stage")
			if rc != tc.wantRC {
				t.Fatalf("%s rc=%d, want %d\n%s", tc.name, rc, tc.wantRC, out.String())
			}
			if !strings.Contains(out.String(), tc.wantText) {
				t.Fatalf("%s output missing %q:\n%s", tc.name, tc.wantText, out.String())
			}
			if tc.wantRC == 1 && !strings.Contains(out.String(), "reproduce locally (colima):") {
				t.Fatalf("%s missing colima reproduce command:\n%s", tc.name, out.String())
			}
			if strings.Contains(out.String(), "已回退") {
				t.Fatalf("%s unexpectedly triggered fallback:\n%s", tc.name, out.String())
			}
		})
	}
}

func TestRemoteLinuxMissingImageTriggersPrepareNoFallback(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")

	// Empty mock_images.txt so image check fails and triggers remote prepare.
	if err := os.WriteFile(env.imagesFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	r1, out1 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r1.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	r1.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int { return 0 }
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("missing image prepare + run rc=%d, want 0\n%s", rc, out1.String())
	}
	started, _ := os.ReadFile(env.startedLog)
	if !strings.Contains(string(started), "-linux-gui-amd64.service") || strings.Contains(string(started), "-linux-gui.service") {
		t.Fatalf("expected single combined unit -linux-gui-amd64.service without separate prep unit, got:\n%s", string(started))
	}
	if cnt := strings.Count(string(started), "-linux-gui-amd64.service "); cnt != 1 {
		t.Fatalf("expected 1 systemd-run invocation, got %d:\n%s", cnt, string(started))
	}
	logDir := latestLogDir(t, env.stateDir)
	fullLog, err := os.ReadFile(filepath.Join(logDir, "linux-gui.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fullLog), "unattended=0") || !strings.Contains(string(fullLog), "prepare") || !strings.Contains(string(fullLog), "container-test: x11 passed") {
		t.Fatalf("linux-gui.log missing non-unattended prepare + test trace:\n%s", string(fullLog))
	}
	if strings.Count(string(fullLog), "container-test: images ready") != 1 {
		t.Fatalf("prepare log duplicated in linux-gui.log:\n%s", string(fullLog))
	}
	if envReport, err := os.ReadFile(filepath.Join(logDir, "env.txt")); err != nil || !strings.Contains(string(envReport), "remote_linux_prepared=1") {
		t.Fatalf("env.txt missing remote_linux_prepared=1: err=%v\n%s", err, envReport)
	}

	// Prepare build failure must NOT fallback to local colima.
	if err := os.WriteFile(env.imagesFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.controlDir, "prepare_fail"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2, out2 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	r2.ProbeHost = func(h Host) (bool, string) {
		if h == HostLinux {
			t.Fatalf("prepare failure must not probe local colima")
		}
		return true, ""
	}
	r2.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			t.Fatalf("prepare failure must not fallback locally")
		}
		return 0
	}
	if rc := r2.RunTier("stage"); rc != 1 || strings.Contains(out2.String(), "已回退") || !strings.Contains(out2.String(), "remote prepare failed") {
		t.Fatalf("prepare failure rc=%d, want 1 without fallback and with prepare failure note\n%s", rc, out2.String())
	}
}

func TestRemoteLinuxPrestartConcurrencyAndEarlyAbortCleanup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// A. Prestart begins while notify runs, then joins in order with gui targets.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")

	r1, out1 := env.newRunner("AMBI_TEST_STEPS=notify gui")
	r1.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	r1.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		if strings.HasSuffix(argv[0], "verify-notify.sh") {
			// Wait until pre-started remote unit actually launches during notify!
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if data, err := os.ReadFile(env.startedLog); err == nil && strings.Contains(string(data), "-linux-gui-amd64.service") {
					fmt.Fprintln(w, "notify saw remote prestarted")
					return 0
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("remote linux unit did not prestart during preceding notify step")
		}
		fmt.Fprintf(w, "ran %s\n", argv[0])
		return 0
	}
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("prestart gui rc=%d, want 0\n%s", rc, out1.String())
	}
	sOut := out1.String()
	iNotify := strings.Index(sOut, "=== notify")
	iGUI := strings.Index(sOut, "=== gui\n")
	iDarwin := strings.Index(sOut, "=== gui (darwin)")
	iLinux := strings.Index(sOut, "=== gui (linux)")
	iWindows := strings.Index(sOut, "=== gui (windows)")
	if !(iNotify >= 0 && iNotify < iGUI && iGUI < iDarwin && iDarwin < iLinux && iLinux < iWindows) {
		t.Fatalf("unexpected step join output order:\n%s", sOut)
	}

	// B. Early abort before reaching gui (KEEP_GOING=0) must stop remote unit & clean containers.
	env2 := newFakeRemoteEnv(t)
	env2.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(env2.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2, out2 := env2.newRunner("AMBI_TEST_STEPS=notify gui", "AMBI_TEST_KEEP_GOING=0")
	r2.ProbeHost = func(Host) (bool, string) { return true, "" }
	r2.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if strings.HasSuffix(argv[0], "verify-notify.sh") {
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if data, err := os.ReadFile(env2.startedLog); err == nil && strings.Contains(string(data), "-linux-gui-amd64.service") {
					return 1 // fail notify to abort tier early
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("remote unit never started before early failure")
		}
		t.Fatalf("gui should not execute after early failure: %v", argv)
		return 1
	}
	if rc := r2.RunTier("stage"); rc != 1 {
		t.Fatalf("early abort rc=%d, want 1\n%s", rc, out2.String())
	}
	stopped2, _ := os.ReadFile(env2.stoppedLog)
	if !strings.Contains(string(stopped2), "-linux-gui-amd64.service") {
		t.Fatalf("early abort did not stop prestarted remote unit; stopped=%q", string(stopped2))
	}
	docker2, _ := os.ReadFile(env2.dockerLog)
	if !strings.Contains(string(docker2), "rm -f c-live-1") {
		t.Fatalf("early abort did not remove labeled containers; docker=%q", string(docker2))
	}

	// C. Direct ctx cancellation (simulating Ctrl-C) stops running remote unit & containers.
	env3 := newFakeRemoteEnv(t)
	if err := os.WriteFile(env3.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	r3, _ := env3.newRunner()
	task, err := r3.newRemoteTask("ctrlc-sess", env3.repo, env3.repo, "", "", time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx3, cancel3 := context.WithCancel(context.Background())
	var cs3 cleanupStack
	task.start(ctx3, &cs3)
	deadline3 := time.Now().Add(20 * time.Second)
	started3 := false
	for time.Now().Before(deadline3) {
		if data, err := os.ReadFile(env3.startedLog); err == nil && strings.Contains(string(data), "ctrlc-sess-linux-gui-amd64.service") {
			started3 = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !started3 {
		t.Fatalf("remote unit never started before cancel")
	}
	cancel3()
	cs3.runAll()
	out3 := task.wait()
	if out3.class != remoteOutcomeCancelled {
		t.Fatalf("cancelled class = %s, want cancelled", out3.class)
	}
	stopped3, _ := os.ReadFile(env3.stoppedLog)
	if !strings.Contains(string(stopped3), "ambi-test-ctrlc-sess-linux-gui-amd64.service") {
		t.Fatalf("Ctrl-C cancel did not stop remote unit; stopped=%q", string(stopped3))
	}
	docker3, _ := os.ReadFile(env3.dockerLog)
	if !strings.Contains(string(docker3), "rm -f c-live-1") {
		t.Fatalf("Ctrl-C cancel did not remove remote containers; docker=%q", string(docker3))
	}
	if exits3, _ := os.ReadFile(env3.ctlExitLog); len(bytes.TrimSpace(exits3)) == 0 {
		t.Fatalf("Ctrl-C cancel did not close SSH ControlMaster")
	}
}

func TestRemoteLinuxNativeLayerDualArchAndFallbackDedup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/nativedeps/manifest.go", "package nativedeps\n")

	// 1. Native layer change runs remote amd64 AND local colima arm64 concurrently.
	r1, out1 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	var linuxProbes atomic.Int32
	r1.ProbeHost = func(h Host) (bool, string) {
		if h == HostLinux {
			linuxProbes.Add(1)
		}
		return true, ""
	}
	var arm64Calls atomic.Int32
	r1.ExecStep = func(_ string, _ []string, w io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" && slices.Contains(argv, "--arch") && slices.Contains(argv, "arm64") {
			arm64Calls.Add(1)
			fmt.Fprintln(w, "local arm64 ok")
		}
		return 0
	}
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("dual-arch rc=%d, want 0\n%s", rc, out1.String())
	}
	if linuxProbes.Load() != 1 || arm64Calls.Load() != 1 {
		t.Fatalf("expected 1 local colima arm64 run alongside remote amd64, probes=%d arm64=%d", linuxProbes.Load(), arm64Calls.Load())
	}
	if !strings.Contains(out1.String(), "=== gui (linux-arm64)") || !strings.Contains(out1.String(), "=== gui (linux)") {
		t.Fatalf("dual-arch output missing linux or linux-arm64 sections:\n%s", out1.String())
	}

	// 2. When remote fails infra AND native-layer local arm64 already runs, fallback deduplicates colima runs.
	if err := os.WriteFile(filepath.Join(env.controlDir, "ssh_down"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2, out2 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r2.ProbeHost = func(Host) (bool, string) { return true, "" }
	var colimaCount atomic.Int32
	r2.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			colimaCount.Add(1)
		}
		return 0
	}
	if rc := r2.RunTier("stage"); rc != 0 {
		t.Fatalf("dual-arch fallback dedup rc=%d, want 0\n%s", rc, out2.String())
	}
	if colimaCount.Load() != 1 {
		t.Fatalf("expected deduplicated single colima run on fallback, got %d", colimaCount.Load())
	}
	if !strings.Contains(out2.String(), "已回退") {
		t.Fatalf("missing 已回退 label on dual-arch fallback:\n%s", out2.String())
	}
}

func TestRemoteLinuxProbeFailuresCollectRecoveryAndUnchangedSkip(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. Non-Linux change under gui-if-touched must NOT launch remote prestart or SSH.
	envSkip := newFakeRemoteEnv(t)
	envSkip.commitFile("internal/platform/darwin/win_darwin.go", "package darwin\n")
	rSkip, _ := envSkip.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rSkip.ProbeHost = func(h Host) (bool, string) {
		if h == HostLinux {
			t.Fatalf("darwin-only change must not probe HostLinux")
		}
		return true, ""
	}
	rSkip.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int { return 0 }
	if rc := rSkip.RunTier("stage"); rc != 0 {
		t.Fatalf("darwin-only gui-if-touched rc=%d, want 0", rc)
	}
	if data, err := os.ReadFile(envSkip.sshCallsLog); err == nil && len(bytes.TrimSpace(data)) > 0 {
		t.Fatalf("darwin-only change must not invoke ssh, got:\n%s", string(data))
	}

	// 2. Resource probe failures (low RAM+swap, docker unavailable, missing bare repo) trigger fallback.
	for _, tc := range []struct {
		name  string
		setup func(e *fakeRemoteEnv)
	}{
		{
			name: "low_ram_plus_swap",
			setup: func(e *fakeRemoteEnv) {
				if err := os.WriteFile(e.meminfoFile, []byte("MemTotal:        2048000 kB\nMemAvailable:    1024000 kB\nSwapTotal:       1024000 kB\nSwapFree:        1024000 kB\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "docker_unavailable",
			setup: func(e *fakeRemoteEnv) {
				if err := os.WriteFile(filepath.Join(e.controlDir, "docker_fail"), []byte("1"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing_bare_repo",
			setup: func(e *fakeRemoteEnv) {
				_ = os.RemoveAll(filepath.Join(e.remoteRoot, "repo.git"))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newFakeRemoteEnv(t)
			env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
			tc.setup(env)
			r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
			r.ProbeHost = func(Host) (bool, string) { return true, "" }
			fallbackRan := false
			r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
				if filepath.Base(argv[0]) == "container-test.sh" {
					fallbackRan = true
				}
				return 0
			}
			if rc := r.RunTier("stage"); rc != 0 || !fallbackRan || !strings.Contains(out.String(), "已回退") {
				t.Fatalf("%s expected local fallback: rc=%d fallbackRan=%v\n%s", tc.name, rc, fallbackRan, out.String())
			}
		})
	}

	// 3. Collect-mode classification: systemd --collect GC removes unit (LoadState=not-found)
	// while ExecStopPost systemd.result and rc preserve exact outcome.
	for _, tc := range []struct {
		name      string
		poll      remotePollResult
		wantClass remoteOutcomeClass
		wantRC    int
	}{
		{
			name: "collected_pass_with_rc0",
			poll: remotePollResult{
				loadState: "not-found", activeState: "inactive", result: "success",
				serviceResult: "success", hasRC: true, rcVal: 0,
			},
			wantClass: remoteOutcomePass,
			wantRC:    0,
		},
		{
			name: "collected_timeout_preserved",
			poll: remotePollResult{
				loadState: "not-found", activeState: "inactive", result: "success",
				serviceResult: "timeout", lockAcquired: true,
			},
			wantClass: remoteOutcomeTimeout,
			wantRC:    1,
		},
		{
			name: "collected_oom_preserved",
			poll: remotePollResult{
				loadState: "not-found", activeState: "inactive", result: "success",
				serviceResult: "oom-kill",
			},
			wantClass: remoteOutcomeOOM,
			wantRC:    1,
		},
		{
			name: "collected_vanished_without_result",
			poll: remotePollResult{
				loadState: "not-found", activeState: "inactive", result: "success",
			},
			wantClass: remoteOutcomeInfraFail,
			wantRC:    2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyRemoteUnitResult(tc.poll, nil)
			if got.class != tc.wantClass || got.rc != tc.wantRC {
				t.Fatalf("%s = (%s, %d), want (%s, %d)", tc.name, got.class, got.rc, tc.wantClass, tc.wantRC)
			}
		})
	}

	// 4. Incremental poll output parsing advances byte offsets cleanly.
	rawPoll1 := "__AMBI_STATE_BEGIN__\n__AMBI_SCTL_RC__=0\nLoadState=loaded\nActiveState=active\nResult=\n__AMBI_RESULT_FILE__\n__AMBI_RC_FILE__\n__AMBI_LOCK_TIMEOUT__=0\n__AMBI_LOG_OFFSET__=128\n__AMBI_SUMMARY_BEGIN__\ncontainer-test: x11 started (timeout 1500s)\n__AMBI_SUMMARY_END__\n__AMBI_POLL_END__\n"
	p1, ok := parsePollOutput(rawPoll1, 0)
	if !ok || p1.newOffset != 128 || len(p1.summaryLines) != 1 || p1.activeState != "active" {
		t.Fatalf("parsePollOutput 1 = (%+v, %v)", p1, ok)
	}
	rawPoll2 := "__AMBI_STATE_BEGIN__\n__AMBI_SCTL_RC__=0\nLoadState=loaded\nActiveState=inactive\nResult=success\n__AMBI_RESULT_FILE__\nSERVICE_RESULT=success\n__AMBI_RC_FILE__\n0\n__AMBI_LOCK_TIMEOUT__=0\n__AMBI_LOG_OFFSET__=256\n__AMBI_SUMMARY_BEGIN__\ncontainer-test: x11 passed in 2s\n__AMBI_SUMMARY_END__\n__AMBI_POLL_END__\n"
	p2, ok := parsePollOutput(rawPoll2, p1.newOffset)
	if !ok || p2.newOffset != 256 || !p2.hasRC || p2.rcVal != 0 || p2.serviceResult != "success" {
		t.Fatalf("parsePollOutput 2 = (%+v, %v)", p2, ok)
	}

	// 5. Multi-poll incremental summary + gzip fetch retry on direct runGUITargets call.
	envInc := newFakeRemoteEnv(t)
	envInc.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	if err := os.WriteFile(envInc.behavior, []byte("step_log"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envInc.controlDir, "gzip_fail_count"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rInc, outInc := envInc.newRunner()
	rInc.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	logDirInc := t.TempDir()
	ctxInc := &stepContext{
		ctx:     context.Background(),
		session: "inc-sess",
		tier:    TierStage,
		workDir: envInc.repo,
		logDir:  logDirInc,
		hasBase: true,
		changed: []string{"internal/platform/x11/x11_linux_test.go"},
	}
	if rc := rInc.runGUITargets(ctxInc, "gui-if-touched", []string{"linux"}, true, GUIPlan{}, outInc); rc != 0 {
		t.Fatalf("incremental multi-poll + gzip retry rc=%d, want 0\n%s", rc, outInc.String())
	}
	if !strings.Contains(outInc.String(), "container-test: x11 started") ||
		!strings.Contains(outInc.String(), "container-test: x11 passed") {
		t.Fatalf("missing incremental summary lines:\n%s", outInc.String())
	}
	fullInc, err := os.ReadFile(filepath.Join(logDirInc, "linux-gui.log"))
	if err != nil || !strings.Contains(string(fullInc), "verbose post line") {
		t.Fatalf("pulled linux-gui.log after retry missing full body: err=%v\n%s", err, string(fullInc))
	}
}

func TestRemoteR1ValidationSanitizationAndControlPath(t *testing.T) {
	t.Parallel()
	// 1. Alias validation must reject user@host, ports, IPv4, IPv6 without echoing input.
	for _, badAlias := range []string{
		"ci@ambi-vps",
		"ambi-vps:2222",
		"192.0.2.10",
		"2001:db8::1",
		"[2001:db8::1]",
		"-oProxyCommand=evil",
		"ambi vps",
	} {
		err := validateRemoteHostAlias(badAlias)
		if err == nil {
			t.Fatalf("validateRemoteHostAlias(%q) succeeded, want error", badAlias)
		}
		if strings.Contains(err.Error(), badAlias) {
			t.Fatalf("validateRemoteHostAlias(%q) leaked raw input in error: %v", badAlias, err)
		}
	}
	if err := validateRemoteHostAlias("ambi-vps_01.internal"); err != nil {
		t.Fatalf("valid alias rejected: %v", err)
	}

	// 2. WPE image reference validation.
	if err := validateLinuxContainerImage("ghcr.io/example/wpe-runtime:2.56-amd64@sha256:" + strings.Repeat("a", 64)); err != nil {
		t.Fatalf("valid WPE image rejected: %v", err)
	}
	for _, badImg := range []string{"-bad-image", "img;rm -rf /", "img with space", "img\nnewline"} {
		if err := validateLinuxContainerImage(badImg); err == nil {
			t.Fatalf("validateLinuxContainerImage(%q) succeeded, want error", badImg)
		}
	}

	// 3. Error sanitization masks IPs, user@host, key paths while preserving diagnostic prefix & timestamps.
	rawErr := "PROBE_FAIL: 12:34:56 ssh user@203.0.113.5 [2001:db8::42]: IdentityFile /Users/secret/.ssh/id_ed25519 refused"
	sanitized := sanitizeRemoteError(rawErr)
	for _, sensitive := range []string{"user@", "203.0.113.5", "2001:db8::42", "/Users/secret/.ssh/id_ed25519"} {
		if strings.Contains(sanitized, sensitive) {
			t.Fatalf("sanitizeRemoteError leaked %q in %q", sensitive, sanitized)
		}
	}
	if !strings.Contains(sanitized, "PROBE_FAIL:") || !strings.Contains(sanitized, "12:34:56") {
		t.Fatalf("sanitizeRemoteError stripped required diagnostics/timestamp: %q", sanitized)
	}

	// 4. ControlPath length and character safety.
	if isSafeControlPath("/tmp/bad space/c.ctl") || isSafeControlPath("/tmp/bad%h/c.ctl") || isSafeControlPath(strings.Repeat("/a", 50)) {
		t.Fatal("isSafeControlPath accepted unsafe path")
	}
	ctl, ctlDir, err := resolveSSHControlPath(filepath.Join(t.TempDir(), "with space"), "sess-1", "ambi-vps")
	if ctlDir != "" {
		defer os.RemoveAll(ctlDir)
	}
	if err != nil || !isSafeControlPath(ctl) {
		t.Fatalf("resolveSSHControlPath with space stateDir = (%q, %q, %v)", ctl, ctlDir, err)
	}

	// 5. closeSSHControlMaster preserves live master sockets when -O exit fails & -O check succeeds,
	// and unlinks dead sockets when -O check fails.
	if runtime.GOOS != "windows" && runtime.GOOS != "js" {
		binDir := t.TempDir()
		ctlSock := filepath.Join(t.TempDir(), "master.ctl")
		if err := os.WriteFile(ctlSock, []byte("live"), 0o600); err != nil {
			t.Fatal(err)
		}
		sshWrap := filepath.Join(binDir, "ssh")
		checkFailFlag := filepath.Join(binDir, "check_fail")
		script := fmt.Sprintf(`#!/usr/bin/env bash
case "${2:-}" in
  exit) exit 1 ;;
  check)
    if [[ -f %q ]]; then exit 255; fi
    exit 0
    ;;
esac
exit 0
`, checkFailFlag)
		if err := os.WriteFile(sshWrap, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		closeSSHControlMaster(sshWrap, "ambi-vps", ctlSock, false)
		if _, err := os.Stat(ctlSock); err != nil {
			t.Fatalf("live socket unlinked despite ssh -O check returning 0: %v", err)
		}
		if err := os.WriteFile(checkFailFlag, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		closeSSHControlMaster(sshWrap, "ambi-vps", ctlSock, false)
		if _, err := os.Stat(ctlSock); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("dead socket not unlinked when ssh -O check failed: %v", err)
		}
	}
}

func TestRemoteR1PlanExactPathLegacySnapshotAndWPE(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}

	// 1. Custom path ending in container-test.sh must NOT trigger remote offloading.
	dir := t.TempDir()
	loadPlan := func(extra ...string) linuxGUIPlan {
		baseEnv := []string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
			"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
			"AMBI_TEST_REMOTE_LINUX=ambi-vps",
		}
		cfg, err := LoadConfig(DefaultManifest(), append(baseEnv, extra...))
		if err != nil {
			t.Fatalf("LoadConfig(%v): %v", extra, err)
		}
		r, _ := NewRunner(DefaultManifest(), cfg, dir, io.Discard, io.Discard)
		return r.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
	}
	if p := loadPlan("AMBI_TEST_GUI_LINUX=/tmp/custom/container-test.sh x11"); p.useRemote || !p.enabled {
		t.Fatalf("custom /tmp/custom/container-test.sh wrongly offloaded remotely: %+v", p)
	}
	if p := loadPlan("AMBI_TEST_GUI_LINUX=./scripts/linux/container-test.sh x11"); !p.useRemote {
		t.Fatalf("./scripts/linux/container-test.sh should offload remotely: %+v", p)
	}

	// 2a. Legacy container-test.sh lacking --arch) stays local without remote offloading.
	envLegacy := newFakeRemoteEnv(t)
	legacyScript := `#!/usr/bin/env bash
set -eu
echo "container-test: args=$*"
exit 0
`
	if err := os.WriteFile(filepath.Join(envLegacy.repo, "scripts/linux/container-test.sh"), []byte(legacyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	envLegacy.commitFile("scripts/linux/container-test.sh", legacyScript)
	if out, err := exec.Command("git", "-C", envLegacy.repo, "branch", "-f", "base", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git branch -f base HEAD: %v\n%s", err, out)
	}
	envLegacy.commitFile("e2e/gui_webview_linux_test.go", "package e2e\n")

	rLegacy, outLegacy := envLegacy.newRunner(
		"AMBI_TEST_STEPS=gui-if-touched",
		"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh wpe",
	)
	rLegacy.ProbeHost = func(Host) (bool, string) { return true, "" }
	var localLegacyArgv []string
	rLegacy.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			localLegacyArgv = append([]string(nil), argv...)
		}
		return 0
	}
	if rc := rLegacy.RunTier("stage"); rc != 0 {
		t.Fatalf("legacy container-test local path rc=%d, want 0\n%s", rc, outLegacy.String())
	}
	if started, _ := os.ReadFile(envLegacy.startedLog); len(started) > 0 {
		t.Fatalf("legacy script without --arch) must not offload remotely:\n%s", started)
	}
	if !slices.Equal(localLegacyArgv, []string{"scripts/linux/container-test.sh", "wpe"}) {
		t.Fatalf("legacy local argv = %v, want container-test.sh wpe", localLegacyArgv)
	}

	// 2b. Standard script with --arch) forwards AMBI_LINUX_WPE_IMAGE remotely and into reproduce lines.
	env := newFakeRemoteEnv(t)
	env.commitFile("e2e/gui_webview_linux_test.go", "package e2e\n")
	if err := os.WriteFile(env.behavior, []byte("fail1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, out := env.newRunner(
		"AMBI_TEST_STEPS=gui-if-touched",
		"AMBI_TEST_GUI_LINUX=scripts/linux/container-test.sh wpe",
		"AMBI_LINUX_WPE_IMAGE=ghcr.io/example/wpe:2.56",
	)
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	if rc := r.RunTier("stage"); rc != 1 {
		t.Fatalf("WPE passthrough test_fail rc=%d, want 1\n%s", rc, out.String())
	}
	if !strings.Contains(out.String(), "wpe_img=ghcr.io/example/wpe:2.56") {
		t.Fatalf("AMBI_LINUX_WPE_IMAGE missing from remote invocation:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "reproduce on remote") ||
		!strings.Contains(out.String(), "AMBI_LINUX_WPE_IMAGE=") ||
		!strings.Contains(out.String(), "ghcr.io/example/wpe:2.56") {
		t.Fatalf("reproduce lines missing AMBI_LINUX_WPE_IMAGE:\n%s", out.String())
	}

	// 3. Invalid AMBI_LINUX_WPE_IMAGE fails as infra/config error before starting container-test.
	_ = os.Remove(env.startedLog)
	rBadWPE, outBad := env.newRunner(
		"AMBI_TEST_STEPS=gui-if-touched",
		"AMBI_TEST_REMOTE_LINUX_FALLBACK=fail",
		"AMBI_LINUX_WPE_IMAGE=bad;rm",
	)
	if rc := rBadWPE.RunTier("stage"); rc != 2 {
		t.Fatalf("invalid WPE image rc=%d, want 2\n%s", rc, outBad.String())
	}
	if started, _ := os.ReadFile(env.startedLog); len(started) > 0 {
		t.Fatalf("invalid WPE image unexpectedly started remote unit:\n%s", started)
	}
}

func TestRemoteR1ConcurrentSnapshotsLockCheckoutAndRefs(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Concurrent createGitSnapshot calls on the same repo must synchronize cleanly.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tree, commit, err := createGitSnapshot(context.Background(), repo, fmt.Sprintf("conc-%d", idx))
			if err != nil {
				errs <- err
				return
			}
			if tree == "" || commit == "" {
				errs <- errors.New("empty tree or commit hash")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent createGitSnapshot failed: %v", err)
	}

	// Two consecutive snapshots on the same worktree keep distinct refs/ambi-test/<wtKey>-<tree[:8]>,
	// and checkout happens inside systemd-run (after flock), not right after push.
	env := newFakeRemoteEnv(t)
	preUnitWorkExists := filepath.Join(env.controlDir, "pre_unit_work_exists")
	sshOrig := filepath.Join(env.mockBin, "ssh")
	sshWrap := filepath.Join(env.controlDir, "ssh_check_checkout")
	wrapScript := fmt.Sprintf(`#!/usr/bin/env bash
set -eu
for a in "$@"; do
  if [[ $a == git-receive-pack* ]]; then
    exec %q "$@"
  fi
done
stdin=$(cat)
if grep -q 'RuntimeMaxSec=' <<<"$stdin"; then
  if [[ -d %q/work ]] && find %q/work -mindepth 1 -maxdepth 1 | grep -q .; then
    echo "1" >> %q
  fi
fi
exec %q "$@" <<<"$stdin"
`, sshOrig, env.remoteRoot, env.remoteRoot, preUnitWorkExists, sshOrig)
	if err := os.WriteFile(sshWrap, []byte(wrapScript), 0o755); err != nil {
		t.Fatal(err)
	}

	env.commitFile("internal/platform/x11/a_linux.go", "package x11\nvar v = 1\n")
	r1, out1 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r1.remoteHooks.sshBin = sshWrap
	if rc := r1.RunTier("stage"); rc != 0 {
		t.Fatalf("run 1 rc=%d\n%s", rc, out1.String())
	}
	if _, err := os.Stat(preUnitWorkExists); err == nil {
		t.Fatalf("remote worktree was checked out BEFORE entering systemd-run run.lock!")
	}

	if err := os.WriteFile(filepath.Join(env.repo, "internal/platform/x11/untracked_r1.go"), []byte("package x11\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r2, out2 := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	if rc := r2.RunTier("stage"); rc != 0 {
		t.Fatalf("run 2 rc=%d\n%s", rc, out2.String())
	}

	refsOut, err := exec.Command("git", "-C", filepath.Join(env.remoteRoot, "repo.git"), "for-each-ref", "--format=%(refname)", "refs/ambi-test/").CombinedOutput()
	if err != nil {
		t.Fatalf("for-each-ref: %v\n%s", err, refsOut)
	}
	refLines := strings.Fields(strings.TrimSpace(string(refsOut)))
	if len(refLines) < 2 {
		t.Fatalf("expected 2 non-clobbering refs in refs/ambi-test/, got %d: %v", len(refLines), refLines)
	}
}

func TestRemoteR1TimeoutClassificationLockVsExecutionAndMissingRC(t *testing.T) {
	t.Parallel()
	// 1. Unit classification matrix for P1-3, P1-4, and OOM priority.
	for _, tc := range []struct {
		name      string
		poll      remotePollResult
		wantClass remoteOutcomeClass
		wantRC    int
	}{
		{
			name: "timeout_before_lock_acquired_is_infra_fail",
			poll: remotePollResult{
				loadState: "failed", activeState: "failed", serviceResult: "timeout",
				lockAcquired: false,
			},
			wantClass: remoteOutcomeInfraFail,
			wantRC:    2,
		},
		{
			name: "timeout_after_lock_acquired_is_test_timeout",
			poll: remotePollResult{
				loadState: "failed", activeState: "failed", serviceResult: "timeout",
				lockAcquired: true,
			},
			wantClass: remoteOutcomeTimeout,
			wantRC:    1,
		},
		{
			name: "result_success_without_unit_rc_is_infra_fail",
			poll: remotePollResult{
				loadState: "loaded", activeState: "inactive", serviceResult: "success",
				hasRC: false,
			},
			wantClass: remoteOutcomeInfraFail,
			wantRC:    2,
		},
		{
			name: "exit_code_without_unit_rc_is_infra_fail",
			poll: remotePollResult{
				loadState: "failed", activeState: "failed", serviceResult: "exit-code",
				execMainStatus: 1, hasExecStatus: true, hasRC: false,
			},
			wantClass: remoteOutcomeInfraFail,
			wantRC:    2,
		},
		{
			name: "container_oom_marker_overrides_exit_rc",
			poll: remotePollResult{
				loadState: "failed", activeState: "failed", serviceResult: "exit-code",
				hasRC: true, rcVal: 1, oomDetected: true,
			},
			wantClass: remoteOutcomeOOM,
			wantRC:    1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyRemoteUnitResult(tc.poll, nil)
			if got.class != tc.wantClass || got.rc != tc.wantRC {
				t.Fatalf("%s = (%s, %d), want (%s, %d)", tc.name, got.class, got.rc, tc.wantClass, tc.wantRC)
			}
		})
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}

	// 2. End-to-end: Result=timeout WITHOUT lock.acquired triggers FALLBACK=local.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(env.behavior, []byte("timeout"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Replace timeout branch in systemd-run with one that does NOT touch lock.acquired.
	origSystemdRun, err := os.ReadFile(filepath.Join(env.remoteBin, "systemd-run"))
	if err != nil {
		t.Fatal(err)
	}
	noAcqSystemdRun := strings.ReplaceAll(string(origSystemdRun), `: > "$runs_sub/lock.acquired"`, `:`)
	if err := os.WriteFile(filepath.Join(env.remoteBin, "systemd-run"), []byte(noAcqSystemdRun), 0o755); err != nil {
		t.Fatal(err)
	}
	r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	r.ProbeHost = func(Host) (bool, string) { return true, "" }
	fbRan := false
	r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			fbRan = true
		}
		return 0
	}
	if rc := r.RunTier("stage"); rc != 0 || !fbRan || !strings.Contains(out.String(), "已回退") {
		t.Fatalf("timeout without lock.acquired should trigger fallback: rc=%d fbRan=%v\n%s", rc, fbRan, out.String())
	}
}

func TestRemoteR1AmbiguousStartRecoveryAndPollErrorNotSwallowed(t *testing.T) {
	t.Parallel()
	// 1. parsePollOutput must reject systemctl non-zero exit codes.
	badPoll := "__AMBI_STATE_BEGIN__\n__AMBI_SCTL_RC__=1\nLoadState=loaded\nActiveState=inactive\n__AMBI_POLL_END__\n"
	if _, ok := parsePollOutput(badPoll, 0); ok {
		t.Fatal("parsePollOutput accepted __AMBI_SCTL_RC__=1")
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}

	// 2. Ambiguous systemd-run drop AFTER starting the unit recovers without starting a second unit.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(env.behavior, []byte("step_log"), 0o644); err != nil {
		t.Fatal(err)
	}
	sshOrig := filepath.Join(env.mockBin, "ssh")
	dropFlag := filepath.Join(env.controlDir, "drop_once_after_start")
	if err := os.WriteFile(dropFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	sctlFailFlag := filepath.Join(env.controlDir, "sctl_fail_once")
	if err := os.WriteFile(sctlFailFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	sshWrap := filepath.Join(env.controlDir, "ssh_ambiguous_wrap")
	wrapBody := fmt.Sprintf(`#!/usr/bin/env bash
set -eu
for a in "$@"; do
  if [[ $a == git-receive-pack* || $a == -O ]]; then
    exec %q "$@"
  fi
done
stdin=$(cat)
if [[ -f %q ]] && grep -q 'RuntimeMaxSec=' <<<"$stdin"; then
  rm -f %q
  %q "$@" <<<"$stdin" || true
  exit 255
fi
if [[ -f %q ]] && grep -q '__AMBI_STATE_BEGIN__' <<<"$stdin"; then
  out=$(%q "$@" <<<"$stdin") || exit $?
  if grep -q '__AMBI_SCTL_RC__=0' <<<"$out"; then
    rm -f %q
    printf '%%s\n' "${out/__AMBI_SCTL_RC__=0/__AMBI_SCTL_RC__=1}"
    exit 0
  fi
  printf '%%s\n' "$out"
  exit 0
fi
exec %q "$@" <<<"$stdin"
`, sshOrig, dropFlag, dropFlag, sshOrig, sctlFailFlag, sshOrig, sctlFailFlag, sshOrig)
	if err := os.WriteFile(sshWrap, []byte(wrapBody), 0o755); err != nil {
		t.Fatal(err)
	}

	r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	r.remoteHooks.sshBin = sshWrap
	r.remoteHooks.pollInterval = 20 * time.Millisecond
	r.remoteHooks.reconnectGrace = 2 * time.Second
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("ambiguous start + transient systemctl error should recover and pass: rc=%d\n%s", rc, out.String())
	}
	startedData, err := os.ReadFile(env.startedLog)
	if err != nil {
		t.Fatal(err)
	}
	invocations := strings.Count(string(startedData), "-linux-gui-amd64.service ")
	if invocations != 1 {
		t.Fatalf("expected systemd-run to be invoked exactly once, got %d:\n%s", invocations, startedData)
	}
}

func TestRemoteR1StepDeadlineLogFetchPreservesOutcomeAndPrestartAbort(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}

	// 1. AMBI_TEST_STEP_TIMEOUT cancels waitContext promptly and stops an active remote unit.
	// Decouple waiting for the prestarted unit from starting the step timeout timer.
	envStepTO := newFakeRemoteEnv(t)
	envStepTO.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(envStepTO.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	const stepTimeout = 500 * time.Millisecond
	rTO, outTO := envStepTO.newRunner(
		"AMBI_TEST_STEPS=gui-if-touched",
		"AMBI_TEST_STEP_TIMEOUT=500ms",
	)
	rTO.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	rTO.remoteHooks.pollInterval = 20 * time.Millisecond
	rTO.remoteHooks.reconnectGrace = 10 * time.Second
	rTO.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int { return 0 }

	logDirTO := filepath.Join(envStepTO.stateDir, "logs", "step-timeout")
	if err := os.MkdirAll(logDirTO, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDirTO, "env.txt"), []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cleanupsTO cleanupStack
	defer cleanupsTO.runAll()
	runEnvTO := stepRunEnv{
		tier:      TierStage,
		workDir:   envStepTO.repo,
		logDir:    logDirTO,
		hasBase:   true,
		mergeBase: gitRev(t, envStepTO.repo, "base"),
		changed:   []string{"internal/platform/x11/win_linux.go"},
		headRev:   gitRev(t, envStepTO.repo, "HEAD"),
		cleanups:  &cleanupsTO,
		hostMem:   rTO.hostMem(),
	}
	sched, err := rTO.newDAGScheduler(t.Context(), stepTimeout, []string{"gui-if-touched"}, runEnvTO, false, 2)
	if err != nil {
		t.Fatalf("newDAGScheduler: %v", err)
	}
	linuxSlot := guiSlotIndex("linux")
	if linuxSlot < 0 || sched.graph.guiStates[0] == nil {
		t.Fatalf("unexpected DAG graph for gui-if-touched: linuxSlot=%d guiState=%v", linuxSlot, sched.graph.guiStates[0])
	}
	groups := sched.graph.guiStates[0].targetSlots[linuxSlot].spec.remotePlan.groups
	if len(groups) == 0 {
		t.Fatal("expected non-empty remote linux groups for gui-if-touched")
	}
	preTask, err := rTO.newRemoteTask("step-to-prestart", envStepTO.repo, envStepTO.repo, "", logDirTO, stepTimeout, groups, true)
	if err != nil {
		t.Fatalf("newRemoteTask: %v", err)
	}
	preTask.start(sched.schedCtx, &cleanupsTO)
	waitForRemoteUnitStarted(t, preTask, envStepTO.startedLog, preTask.unit)
	sched.graph.guiStates[0].remote = preTask
	sched.run()
	cleanupsTO.runAll()

	if !sched.ran[0] || sched.results[0].Code != 1 {
		t.Fatalf("step timeout ran=%v code=%d, want ran=true code=1\n%s", sched.ran[0], sched.results[0].Code, outTO.String())
	}
	const wantTimeoutMsg = "test.sh: gui-if-touched timed out after 500ms (AMBI_TEST_STEP_TIMEOUT)"
	if !strings.Contains(outTO.String(), wantTimeoutMsg) {
		t.Fatalf("step timeout message missing %q:\n%s", wantTimeoutMsg, outTO.String())
	}
	if stopped, _ := os.ReadFile(envStepTO.stoppedLog); !strings.Contains(string(stopped), preTask.unit) {
		started, _ := os.ReadFile(envStepTO.startedLog)
		sshLog, _ := os.ReadFile(envStepTO.sshCallsLog)
		t.Fatalf("remote unit %s not stopped on step deadline\nstarted=%q\nstopped=%q\nssh=%s\nout=%s", preTask.unit, started, stopped, sshLog, outTO.String())
	}
	stepTOEnvBytes, err := os.ReadFile(filepath.Join(logDirTO, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stepTOEnvBytes), "remote_linux_class=cancelled") || strings.Contains(string(stepTOEnvBytes), "gui-if-touched-prestarted") {
		t.Fatalf("step timeout env.txt unexpected:\n%s", stepTOEnvBytes)
	}

	// 2. Permanent log fetch failure when tests PASSED preserves class=pass, returns exit 2 (attention), NO fallback.
	envPassLogFail := newFakeRemoteEnv(t)
	envPassLogFail.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(envPassLogFail.controlDir, "gzip_fail_count"), []byte("99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rLogPass, outLogPass := envPassLogFail.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	rLogPass.remoteHooks.pollInterval = 10 * time.Millisecond
	rLogPass.remoteHooks.reconnectGrace = 20 * time.Millisecond
	fbRan := false
	rLogPass.ProbeHost = func(Host) (bool, string) { return true, "" }
	rLogPass.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			fbRan = true
		}
		return 0
	}
	if rc := rLogPass.RunTier("stage"); rc != 2 || fbRan {
		t.Fatalf("pass + gzip fetch error rc=%d fbRan=%v, want rc=2 fbRan=false\n%s", rc, fbRan, outLogPass.String())
	}
	envPath := filepath.Join(latestLogDir(t, envPassLogFail.stateDir), "env.txt")
	envBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envBytes), "remote_linux_class=pass") || !strings.Contains(string(envBytes), "remote_linux_log_fetch=failed") {
		t.Fatalf("env.txt did not preserve pass class on log fetch fail:\n%s", envBytes)
	}

	// 3. Permanent log fetch failure when tests FAILED preserves test_fail (rc=1) and does NOT fall back.
	envFailLogFail := newFakeRemoteEnv(t)
	envFailLogFail.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(envFailLogFail.behavior, []byte("fail1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envFailLogFail.controlDir, "gzip_fail_count"), []byte("99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rLogFail, outLogFail := envFailLogFail.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	rLogFail.remoteHooks.pollInterval = 10 * time.Millisecond
	rLogFail.remoteHooks.reconnectGrace = 20 * time.Millisecond
	fbRan2 := false
	rLogFail.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			fbRan2 = true
		}
		return 0
	}
	if rc := rLogFail.RunTier("stage"); rc != 1 || fbRan2 {
		t.Fatalf("fail + gzip fetch error rc=%d fbRan=%v, want rc=1 fbRan=false\n%s", rc, fbRan2, outLogFail.String())
	}

	// 4. Aborting before sweep completes records remote_linux_sweep=unrun in env.txt.
	envEarlyAbort := newFakeRemoteEnv(t)
	envEarlyAbort.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	envEarlyAbort.setSweepScript("#!/usr/bin/env bash\nsleep 2\necho 'sweep: summary stale_units=0 orphan_containers=0'\n")
	rAbort, _ := envEarlyAbort.newRunner("AMBI_TEST_STEPS=notify gui-if-touched", "AMBI_TEST_KEEP_GOING=0")
	rAbort.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if strings.HasSuffix(argv[0], "verify-notify.sh") {
			return 1
		}
		return 0
	}
	if rc := rAbort.RunTier("stage"); rc != 1 {
		t.Fatalf("early abort rc=%d, want 1", rc)
	}
	abortEnvBytes, err := os.ReadFile(filepath.Join(latestLogDir(t, envEarlyAbort.stateDir), "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(abortEnvBytes), "remote_linux_sweep=unrun") {
		t.Fatalf("env.txt should report remote_linux_sweep=unrun on early abort:\n%s", abortEnvBytes)
	}
}

func TestRemoteR1NativeDepsCacheFastPathChunkUploadAndPrepareOffline(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")

	// Payload = 2500 bytes across 3 chunks when depsChunkBytes = 1024.
	payload := bytes.Repeat([]byte("AB\x00\xffZ"), 500)
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	// 1. Slow path: remote missing file triggers downloadNativeDepsFn + 1 MiB (1024B test) chunked SSH upload.
	var dlCalls atomic.Int32
	rSlow, outSlow := env.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rSlow.remoteHooks.depsChunkBytes = 1024
	rSlow.remoteHooks.listNativeDepsFn = func(context.Context, string) ([]nativeDepListEntry, error) {
		return []nativeDepListEntry{{
			Component:     "accesskit",
			Target:        "linux/amd64",
			Version:       "0.0.1-test",
			ArchiveURL:    "https://example.invalid/accesskit.zip",
			ArchiveSHA256: wantHex,
		}}, nil
	}
	rSlow.remoteHooks.downloadNativeDepsFn = func(_ context.Context, _ string, outDir string) error {
		dlCalls.Add(1)
		p := filepath.Join(outDir, "accesskit", "0.0.1-test", "accesskit.zip")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, payload, 0o644)
	}
	if rc := rSlow.RunTier("stage"); rc != 0 {
		t.Fatalf("chunked native deps sync rc=%d\n%s", rc, outSlow.String())
	}
	if dlCalls.Load() != 1 {
		t.Fatalf("dlCalls = %d, want 1", dlCalls.Load())
	}
	sshCalls, _ := os.ReadFile(env.sshCallsLog)
	chunkUploads := strings.Count(string(sshCalls), "CHUNK_LEN_MISMATCH:")
	if chunkUploads != 3 {
		t.Fatalf("chunked SSH upload count = %d, want 3:\n%s", chunkUploads, sshCalls)
	}
	cachedFile := filepath.Join(env.remoteRoot, "deps-cache", "accesskit", "0.0.1-test", "accesskit.zip")
	if gotData, err := os.ReadFile(cachedFile); err != nil || !bytes.Equal(gotData, payload) {
		t.Fatalf("remote deps-cache mismatch: err=%v len=%d", err, len(gotData))
	}

	// 2. Fast path: matching SHA-256 on remote skips downloadNativeDepsFn completely.
	akPkg, ok := nativedeps.Lookup("accesskit", "linux/amd64")
	if !ok {
		t.Fatal("missing compiled accesskit linux/amd64 package")
	}
	fastEnv := newFakeRemoteEnv(t)
	fastEnv.commitFile("internal/nativedeps/manifest.go", string(nativedeps.ManifestSource))
	if out, err := exec.Command("git", "-C", fastEnv.repo, "branch", "-f", "base", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git branch -f base HEAD: %v\n%s", err, out)
	}
	fastEnv.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	fastPkgFile := filepath.Join(fastEnv.remoteRoot, "deps-cache", akPkg.Component, akPkg.Version, filepath.Base(akPkg.Archive.URL))
	if err := os.MkdirAll(filepath.Dir(fastPkgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPkgFile, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Put a tiny shasum/sha256sum mock in remoteBin returning akPkg.Archive.SHA256 for fastPkgFile.
	hashMock := fmt.Sprintf("#!/usr/bin/env bash\nprintf '%%s  %%s\\n' %q \"$1\"\n", strings.ToLower(akPkg.Archive.SHA256))
	for _, cmdName := range []string{"sha256sum", "shasum"} {
		if err := os.WriteFile(filepath.Join(fastEnv.remoteBin, cmdName), []byte(hashMock), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var fastDLCalls atomic.Int32
	rFast, outFast := fastEnv.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rFast.remoteHooks.listNativeDepsFn = func(context.Context, string) ([]nativeDepListEntry, error) {
		return []nativeDepListEntry{{
			Component:     akPkg.Component,
			Target:        akPkg.Target,
			Version:       akPkg.Version,
			ArchiveURL:    akPkg.Archive.URL,
			ArchiveSHA256: akPkg.Archive.SHA256,
		}}, nil
	}
	rFast.remoteHooks.downloadNativeDepsFn = func(context.Context, string, string) error {
		fastDLCalls.Add(1)
		return errors.New("download should not be called on fast path hit")
	}
	if rc := rFast.RunTier("stage"); rc != 0 {
		t.Fatalf("fast-path deps cache run rc=%d\n%s", rc, outFast.String())
	}
	if fastDLCalls.Load() != 0 {
		t.Fatalf("fast-path hit unexpectedly invoked download (%d times)", fastDLCalls.Load())
	}

	// 3. Prepare unit enforces AMBI_AUTO_FETCH=0.
	prepEnv := newFakeRemoteEnv(t)
	if err := os.WriteFile(prepEnv.imagesFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var autoFetchSeen string
	prepContainer := filepath.Join(prepEnv.repo, "scripts/linux/container-test.sh")
	prepBody, err := os.ReadFile(prepContainer)
	if err != nil {
		t.Fatal(err)
	}
	prepRecord := filepath.Join(prepEnv.controlDir, "prepare_autofetch.txt")
	patched := strings.Replace(string(prepBody), `if [[ " $* " == *" prepare "* ]]; then`,
		fmt.Sprintf("if [[ \" $* \" == *\" prepare \"* ]]; then\n  printf '%%s' \"${AMBI_AUTO_FETCH:-unset}\" > %q", prepRecord), 1)
	if err := os.WriteFile(prepContainer, []byte(patched), 0o755); err != nil {
		t.Fatal(err)
	}
	prepEnv.commitFile("scripts/linux/container-test.sh", patched)
	if out, err := exec.Command("git", "-C", prepEnv.repo, "branch", "-f", "base", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git branch -f base HEAD: %v\n%s", err, out)
	}
	prepEnv.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	rPrep, outPrep := prepEnv.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	if rc := rPrep.RunTier("stage"); rc != 0 {
		t.Fatalf("prepare offline rc=%d\n%s", rc, outPrep.String())
	}
	if b, err := os.ReadFile(prepRecord); err != nil || string(b) != "0" {
		autoFetchSeen = string(b)
		t.Fatalf("prepare AMBI_AUTO_FETCH = %q (err=%v), want \"0\"", autoFetchSeen, err)
	}
}

func TestRemoteR1ContainerOOMMarkerFallbackUnavailableAndLogCollision(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix fake remote shell environment")
	}

	// 1. Container oom.detected marker causes remoteOutcomeOOM even when container exit code is 137 / exit-code.
	envOOM := newFakeRemoteEnv(t)
	oomContainer := `#!/usr/bin/env bash
case "${1:-}" in
  --arch) shift 2 ;;
esac
if [[ -n ${AMBI_TEST_OOM_MARKER:-} ]]; then
  printf 'group=x11\n' > "$AMBI_TEST_OOM_MARKER"
fi
exit 1
`
	if err := os.WriteFile(filepath.Join(envOOM.repo, "scripts/linux/container-test.sh"), []byte(oomContainer), 0o755); err != nil {
		t.Fatal(err)
	}
	envOOM.commitFile("scripts/linux/container-test.sh", oomContainer)
	if out, err := exec.Command("git", "-C", envOOM.repo, "branch", "-f", "base", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git branch -f base HEAD: %v\n%s", err, out)
	}
	envOOM.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	rOOM, outOOM := envOOM.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	fbRan := false
	rOOM.ProbeHost = func(Host) (bool, string) { return true, "" }
	rOOM.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		fbRan = true
		return 0
	}
	if rc := rOOM.RunTier("stage"); rc != 1 || fbRan || !strings.Contains(outOOM.String(), "[oom]") {
		t.Fatalf("oom.detected marker failed: rc=%d fbRan=%v\n%s", rc, fbRan, outOOM.String())
	}

	// 2. Local colima unavailable must NOT mark fallback as used (P2-2).
	envNoColima := newFakeRemoteEnv(t)
	envNoColima.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(envNoColima.controlDir, "ssh_down"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rNoColima, outNoColima := envNoColima.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	rNoColima.ProbeHost = func(Host) (bool, string) { return false, "colima stopped" }
	if rc := rNoColima.RunTier("stage"); rc != 2 {
		t.Fatalf("fallback unavailable rc=%d, want 2\n%s", rc, outNoColima.String())
	}
	if strings.Contains(outNoColima.String(), "已回退") {
		t.Fatalf("output falsely reported fallback used when colima was unavailable:\n%s", outNoColima.String())
	}
	noColimaEnv, err := os.ReadFile(filepath.Join(latestLogDir(t, envNoColima.stateDir), "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(noColimaEnv), "remote_linux_fallback=已回退") || !strings.Contains(string(noColimaEnv), "remote_linux_fallback=unavailable") {
		t.Fatalf("env.txt should report remote_linux_fallback=unavailable:\n%s", noColimaEnv)
	}

	// 3. saveFullLog collision avoidance prevents second step from overwriting first linux-gui.log.
	logDir := t.TempDir()
	task := &remoteTask{logDir: logDir}
	p1, err := task.saveFullLog([]byte("run-1\n"))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := task.saveFullLog([]byte("run-2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p1) != "linux-gui.log" || filepath.Base(p2) != "linux-gui-2.log" {
		t.Fatalf("log collision paths = (%q, %q), want linux-gui.log & linux-gui-2.log", p1, p2)
	}
	if b1, _ := os.ReadFile(p1); string(b1) != "run-1\n" {
		t.Fatalf("first log overwritten: %q", b1)
	}
	if b2, _ := os.ReadFile(p2); string(b2) != "run-2\n" {
		t.Fatalf("second log wrong content: %q", b2)
	}
}

func TestRemoteR2PlanFlagsAliasAndSanitization(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeContainerScript := func(body string) {
		p := filepath.Join(dir, "scripts", "linux", "container-test.sh")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeContainerScript("#!/usr/bin/env bash\ncase \"${1:-}\" in\n  --arch) shift 2 ;;\nesac\n")

	for _, cmdLine := range []string{
		"scripts/linux/container-test.sh --arch=bogus x11",
		"scripts/linux/container-test.sh --dry-run x11",
	} {
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + dir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(dir, "none"),
			"AMBI_TEST_STATE_DIR=" + filepath.Join(dir, "state"),
			"AMBI_TEST_REMOTE_LINUX=ambi-vps",
			"AMBI_TEST_GUI_LINUX=" + cmdLine,
		})
		if err != nil {
			t.Fatalf("LoadConfig(%s): %v", cmdLine, err)
		}
		r, _ := NewRunner(DefaultManifest(), cfg, dir, io.Discard, io.Discard)
		p := r.resolveLinuxGUIPlan(dir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
		if !p.enabled || p.useRemote {
			t.Fatalf("command %q must run locally and not offload remotely: %+v", cmdLine, p)
		}
	}

	// Reject letterless numeric/hex shorthand IPs without echoing input.
	for _, bad := range []string{"127.1", "0x7f000001", "0x7f.0.0.1", "0177.0.0.1", "2130706433"} {
		err := validateRemoteHostAlias(bad)
		if err == nil {
			t.Fatalf("validateRemoteHostAlias(%q) = nil, want error", bad)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("validateRemoteHostAlias(%q) leaked input: %v", bad, err)
		}
	}

	// Redact host home paths in errors.
	gotHome := sanitizeRemoteError("failed opening /Users/alice/.ssh/config and /home/ci/.ssh/id_rsa")
	if strings.Contains(gotHome, "/Users/alice") || strings.Contains(gotHome, "/home/ci") || strings.Count(gotHome, "/[REDACTED_HOME]") != 2 {
		t.Fatalf("sanitizeRemoteError did not redact home dirs: %q", gotHome)
	}
}

func TestRemoteR2SingleUnitPrepareRaceAndLogMissing(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. Authoritative in-lock inspect triggers non-unattended prepare inside a single unit without
	// separate pre-lock checkRemoteImages SSH calls, while budget reserves prepare time capped by stepTimeout.
	env := newFakeRemoteEnv(t)
	env.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	if err := os.WriteFile(env.imagesFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r, out := env.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_STEP_TIMEOUT=30m")
	r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	if rc := r.RunTier("stage"); rc != 0 {
		t.Fatalf("in-lock prepare rc=%d, want 0\n%s", rc, out.String())
	}
	started, _ := os.ReadFile(env.startedLog)
	if cnt := strings.Count(string(started), "-linux-gui-amd64.service "); cnt != 1 {
		t.Fatalf("expected 1 single unit invocation, got %d:\n%s", cnt, started)
	}
	rawArgsMatches, _ := filepath.Glob(filepath.Join(env.remoteRoot, "units", "*", "raw_args"))
	if len(rawArgsMatches) != 1 {
		t.Fatalf("expected 1 unit raw_args file, got %v", rawArgsMatches)
	}
	if rawArgs, err := os.ReadFile(rawArgsMatches[0]); err != nil || !strings.Contains(string(rawArgs), "RuntimeMaxSec=1800s") {
		t.Fatalf("expected RuntimeMaxSec capped cleanly at stepTimeout 30m (1800s), err=%v:\n%s", err, rawArgs)
	}
	logDir := latestLogDir(t, env.stateDir)
	fullLog, err := os.ReadFile(filepath.Join(logDir, "linux-gui.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fullLog), "unattended=0") || !strings.Contains(string(fullLog), "container-test: images ready") || !strings.Contains(string(fullLog), "container-test: x11 passed") {
		t.Fatalf("single-unit in-lock prepare log incomplete:\n%s", fullLog)
	}
	if envReport, err := os.ReadFile(filepath.Join(logDir, "env.txt")); err != nil || !strings.Contains(string(envReport), "remote_linux_prepared=1") {
		t.Fatalf("env.txt missing remote_linux_prepared=1: err=%v\n%s", err, envReport)
	}

	// 2. REMOTE_LOG_MISSING preserves terminal pass outcome (returns attention rc=2) without fallback.
	envMissing := newFakeRemoteEnv(t)
	envMissing.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(filepath.Join(envMissing.controlDir, "delete_log"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rMiss, outMiss := envMissing.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=local")
	rMiss.remoteHooks.reconnectGrace = 40 * time.Millisecond
	rMiss.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	rMiss.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		if filepath.Base(argv[0]) == "container-test.sh" {
			t.Fatalf("REMOTE_LOG_MISSING on pass must not fallback locally")
		}
		return 0
	}
	if rc := rMiss.RunTier("stage"); rc != 2 {
		t.Fatalf("REMOTE_LOG_MISSING rc=%d, want 2\n%s", rc, outMiss.String())
	}
	if !strings.Contains(outMiss.String(), "REMOTE_LOG_MISSING") || strings.Contains(outMiss.String(), "已回退") {
		t.Fatalf("unexpected REMOTE_LOG_MISSING output:\n%s", outMiss.String())
	}
}

func TestRemoteR2AmbiguousStartAndCancelPreservesTerminalOutcome(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// Helper to install an intercepting ssh wrapper in front of env.mockBin/ssh.
	installSSHWrapper := func(t *testing.T, body string) string {
		t.Helper()
		dir := t.TempDir()
		p := filepath.Join(dir, "ssh")
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// A1. Signal kill on systemd-run (rc < 0 -> ambiguousStart) + two not-found polls => infra_fail without re-launching.
	envA1 := newFakeRemoteEnv(t)
	envA1.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	startCountA1 := filepath.Join(envA1.controlDir, "wrap_starts")
	wrapA1 := installSSHWrapper(t, fmt.Sprintf(`#!/usr/bin/env bash
last=""
for a in "$@"; do
  last=$a
  case "$a" in
    -O) exec %q "$@" ;;
  esac
done
if [[ $last != "bash -s" ]]; then exec %q "$@"; fi
stdin_tmp=$(mktemp)
cat > "$stdin_tmp"
if grep -q 'SRUN --unit=' "$stdin_tmp"; then
  echo x >> %q
  rm -f "$stdin_tmp"
  kill -KILL $$
fi
if grep -q "__AMBI_STATE_BEGIN__" "$stdin_tmp"; then
  rm -f "$stdin_tmp"
  printf '__AMBI_STATE_BEGIN__\n__AMBI_SCTL_RC__=0\nLoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\n__AMBI_RESULT_FILE__\n__AMBI_RC_FILE__\n__AMBI_LOCK_TIMEOUT__=0\n__AMBI_LOCK_ACQUIRED__=0\n__AMBI_UNIT_STARTED__=0\n__AMBI_OOM_DETECTED__=0\n__AMBI_PREPARED__=0\n__AMBI_PREP_FAILED__=0\n__AMBI_LOG_OFFSET__=0\n__AMBI_SUMMARY_BEGIN__\n__AMBI_SUMMARY_END__\n__AMBI_POLL_END__\n'
  exit 0
fi
exec %q "$@" < "$stdin_tmp"
`, filepath.Join(envA1.mockBin, "ssh"), filepath.Join(envA1.mockBin, "ssh"), startCountA1, filepath.Join(envA1.mockBin, "ssh")))

	rA1, outA1 := envA1.newRunner("AMBI_TEST_STEPS=gui-if-touched", "AMBI_TEST_REMOTE_LINUX_FALLBACK=fail")
	rA1.remoteHooks.sshBin = wrapA1
	if rc := rA1.RunTier("stage"); rc != 2 {
		t.Fatalf("ambiguous sigkill double not-found rc=%d, want 2\n%s", rc, outA1.String())
	}
	if !strings.Contains(outA1.String(), "did not start after ambiguous") {
		t.Fatalf("expected ambiguous not-start diagnostic, got:\n%s", outA1.String())
	}
	if b, _ := os.ReadFile(startCountA1); strings.Count(string(b), "x") != 1 {
		t.Fatalf("expected exactly 1 systemd-run start, got:\n%s", b)
	}

	// A2. Ambiguous sigkill after unit actually started, first poll transiently not-found, second poll recovers.
	envA2 := newFakeRemoteEnv(t)
	envA2.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	startCountA2 := filepath.Join(envA2.controlDir, "wrap_starts")
	pollOnceA2 := filepath.Join(envA2.controlDir, "wrap_polled_once")
	wrapA2 := installSSHWrapper(t, fmt.Sprintf(`#!/usr/bin/env bash
last=""
for a in "$@"; do
  last=$a
  case "$a" in
    -O) exec %q "$@" ;;
  esac
done
if [[ $last != "bash -s" ]]; then exec %q "$@"; fi
stdin_tmp=$(mktemp)
cat > "$stdin_tmp"
if grep -q 'SRUN --unit=' "$stdin_tmp"; then
  echo x >> %q
  %q "$@" < "$stdin_tmp" >/dev/null 2>&1 || true
  rm -f "$stdin_tmp"
  kill -KILL $$
fi
if grep -q "__AMBI_STATE_BEGIN__" "$stdin_tmp" && [[ ! -f %q ]]; then
  : > %q
  rm -f "$stdin_tmp"
  printf '__AMBI_STATE_BEGIN__\n__AMBI_SCTL_RC__=0\nLoadState=not-found\nActiveState=inactive\nSubState=dead\nResult=success\n__AMBI_RESULT_FILE__\n__AMBI_RC_FILE__\n__AMBI_LOCK_TIMEOUT__=0\n__AMBI_LOCK_ACQUIRED__=0\n__AMBI_UNIT_STARTED__=0\n__AMBI_OOM_DETECTED__=0\n__AMBI_PREPARED__=0\n__AMBI_PREP_FAILED__=0\n__AMBI_LOG_OFFSET__=0\n__AMBI_SUMMARY_BEGIN__\n__AMBI_SUMMARY_END__\n__AMBI_POLL_END__\n'
  exit 0
fi
exec %q "$@" < "$stdin_tmp"
`, filepath.Join(envA2.mockBin, "ssh"), filepath.Join(envA2.mockBin, "ssh"), startCountA2, filepath.Join(envA2.mockBin, "ssh"), pollOnceA2, pollOnceA2, filepath.Join(envA2.mockBin, "ssh")))

	rA2, outA2 := envA2.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rA2.remoteHooks.sshBin = wrapA2
	rA2.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	if rc := rA2.RunTier("stage"); rc != 0 {
		t.Fatalf("ambiguous sigkill recovery rc=%d, want 0\n%s", rc, outA2.String())
	}
	if b, _ := os.ReadFile(startCountA2); strings.Count(string(b), "x") != 1 {
		t.Fatalf("expected exactly 1 systemd-run start on recovery, got:\n%s", b)
	}

	// B. Context cancellation during fetchRemoteLogWithRetry must NOT overwrite terminal pass outcome.
	envB := newFakeRemoteEnv(t)
	envB.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	fetchStarted := filepath.Join(envB.controlDir, "fetch_started")
	wrapB := installSSHWrapper(t, fmt.Sprintf(`#!/usr/bin/env bash
last=""
for a in "$@"; do
  last=$a
  case "$a" in
    -O) exec %q "$@" ;;
  esac
done
if [[ $last != "bash -s" ]]; then exec %q "$@"; fi
stdin_tmp=$(mktemp)
cat > "$stdin_tmp"
if grep -q "gzip -c" "$stdin_tmp"; then
  rm -f "$stdin_tmp"
  : > %q
  exec sleep 5
fi
exec %q "$@" < "$stdin_tmp"
`, filepath.Join(envB.mockBin, "ssh"), filepath.Join(envB.mockBin, "ssh"), fetchStarted, filepath.Join(envB.mockBin, "ssh")))

	rB, _ := envB.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rB.remoteHooks.sshBin = wrapB
	rB.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	task, err := rB.newRemoteTask("cancel-term", envB.repo, envB.repo, "", t.TempDir(), 5*time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var cs cleanupStack
	task.start(context.Background(), &cs)
	waitStart := time.Now()
	for time.Since(waitStart) < 10*time.Second {
		if _, err := os.Stat(fetchStarted); err == nil {
			task.cancel()
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	<-task.doneCh
	cs.runAll()
	if task.outcome.class != remoteOutcomePass || task.outcome.logFetchErr == nil || task.phase != remotePhaseDone {
		t.Fatalf("cancel during log fetch corrupted terminal state: outcome=%+v phase=%v", task.outcome, task.phase)
	}
}

func TestRemoteR2LockDeadlineClampNativeCacheChunkFailAndMiscP2(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. runGUITargets clamps lockWait against stepCtx.Deadline.
	stateDirLock := t.TempDir()
	repoLock := initTestGitRepo(t)
	lockPath := filepath.Join(stateDirLock, "gui.lock")
	heldLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), StartedAt: "now"}, 0, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer heldLock.Release()

	cfgLock, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + stateDirLock,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(stateDirLock, "none"),
		"AMBI_TEST_STATE_DIR=" + stateDirLock,
		"AMBI_TEST_BASE=base",
		"AMBI_TEST_LOCK_FILE=" + lockPath,
		"AMBI_TEST_LOCK_WAIT=10m",
		"AMBI_TEST_STEP_TIMEOUT=200ms",
		"AMBI_TEST_STEPS=gui",
		"AMBI_TEST_GUI_DARWIN=echo ok",
		"AMBI_TEST_GUI_WINDOWS=echo ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	var lockOut, lockErr bytes.Buffer
	rLock, err := NewRunner(DefaultManifest(), cfgLock, repoLock, &lockOut, &lockErr)
	if err != nil {
		t.Fatal(err)
	}
	rLock.OS = "darwin"
	rLock.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	execCalled := false
	rLock.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int {
		execCalled = true
		return 0
	}
	rLock.lockPollInterval = 20 * time.Millisecond

	// Assert the clamped wait budget directly at acquireGUISharedLockRaw without
	// relying on whole-RunTier wall-clock timing. Use a 30s budget distinct from
	// 10m and cancel immediately once the first waiting line records the clamped
	// remaining duration.
	const clampBudget = 30 * time.Second
	assertClampedRemaining := func(label, log string, minDur, maxDur time.Duration, requireLine bool) {
		t.Helper()
		const prefix = "remaining "
		found := false
		rest := log
		for {
			_, after, ok := strings.Cut(rest, prefix)
			if !ok {
				break
			}
			raw, tail, ok := strings.Cut(after, ")")
			if !ok {
				break
			}
			found = true
			d, parseErr := time.ParseDuration(strings.TrimSpace(raw))
			if parseErr != nil || d < minDur || d > maxDur {
				t.Fatalf("%s logged unexpected remaining %q (parseErr=%v, want [%s, %s])\n%s", label, raw, parseErr, minDur, maxDur, log)
			}
			rest = tail
		}
		if requireLine && !found {
			t.Fatalf("%s missing clamped remaining log line:\n%s", label, log)
		}
	}

	clampCtx, cancelClamp := context.WithTimeout(context.Background(), clampBudget)
	defer cancelClamp()
	clampOut := newTriggerWriter("lock: waiting for", cancelClamp)
	if rel, ok := rLock.acquireGUISharedLockRaw(clampCtx, clampOut); ok {
		rel()
		t.Fatal("acquireGUISharedLockRaw succeeded while exclusive lock was held")
	}
	assertClampedRemaining("acquireGUISharedLockRaw", clampOut.String(), clampBudget-5*time.Second, clampBudget, true)

	rcLock := rLock.RunTier("stage")
	tierLog := lockOut.String() + lockErr.String()
	if rcLock != 1 || execCalled {
		t.Fatalf("locked gui rc=%d execCalled=%v (want rc=1, execCalled=false)\n%s", rcLock, execCalled, tierLog)
	}
	if !strings.Contains(tierLog, "gui: ") {
		t.Fatalf("locked gui output missing gui failure reason:\n%s", tierLog)
	}
	if !strings.Contains(tierLog, "timed out") && !strings.Contains(tierLog, context.DeadlineExceeded.Error()) && !strings.Contains(tierLog, "step deadline expired") {
		t.Fatalf("locked gui output missing lock-wait timeout reason:\n%s", tierLog)
	}
	assertClampedRemaining("RunTier", tierLog, 0, 0, false)

	// 2. Native deps manifest mismatch disables fastpath even when cache file matches current binary SHA.
	envCache := newFakeRemoteEnv(t)
	envCache.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	akPkg, ok := nativedeps.Lookup("accesskit", "linux/amd64")
	if !ok {
		t.Fatal("missing accesskit package")
	}
	payload := []byte("snapshot-mismatch-accesskit-bytes")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])
	rCache, _ := envCache.newRunner()
	tCache, err := rCache.newRemoteTask("deps-snap", envCache.repo, envCache.repo, "", "", time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	tCache.hooks.listNativeDepsFn = func(_ context.Context, _ string) ([]nativeDepListEntry, error) {
		return []nativeDepListEntry{{
			Component: "accesskit", Target: "linux/amd64", Version: akPkg.Version,
			ArchiveURL: akPkg.Archive.URL, ArchiveSHA256: akPkg.Archive.SHA256,
		}}, nil
	}
	if _, fast, err := tCache.resolveRemoteNativeDepItems(envCache.repo, []byte("mismatched-manifest-without-sha")); err != nil || fast {
		t.Fatalf("resolveRemoteNativeDepItems with stale manifest = fast:%v err:%v, want fast=false", fast, err)
	}

	// When snapshot manifest matches modified version on repo commit, chunk upload succeeds;
	// if chunk is truncated in transit, uploadFileChunked fails with CHUNK_LEN_MISMATCH and cleans .incoming.
	envTrunc := newFakeRemoteEnv(t)
	if err := os.WriteFile(filepath.Join(envTrunc.controlDir, "chunk_truncate"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rTrunc, _ := envTrunc.newRunner()
	tTrunc, err := rTrunc.newRemoteTask("chunk-trunc", envTrunc.repo, envTrunc.repo, "", "", time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	tTrunc.ctx = context.Background()
	localSample := filepath.Join(t.TempDir(), "accesskit.zip")
	if err := os.WriteFile(localSample, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tTrunc.uploadFileChunked(localSample, "accesskit/0.0.1-test/accesskit.zip", wantHex); err == nil || !strings.Contains(err.Error(), "CHUNK_LEN_MISMATCH") {
		t.Fatalf("truncated chunk err = %v, want CHUNK_LEN_MISMATCH", err)
	}
	incSession := filepath.Join(envTrunc.remoteRoot, "deps-cache", ".incoming", tTrunc.session, "accesskit", "0.0.1-test")
	if entries, _ := os.ReadDir(incSession); len(entries) != 0 {
		t.Fatalf("leftover incoming staging files after CHUNK_LEN_MISMATCH: %+v", entries)
	}

	// 3. parseSweepOutput skipped-busy state + env.txt report.
	if sw := parseSweepOutput("2026 sweep: skipped: run.lock busy (another sweep holds run.lock)\n"); !sw.skippedBusy || sw.hasLeftovers {
		t.Fatalf("parseSweepOutput busy = %+v, want skippedBusy=true", sw)
	}
	envBusy := newFakeRemoteEnv(t)
	envBusy.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	envBusy.setSweepScript("#!/usr/bin/env bash\necho \"sweep: skipped: run.lock busy\"\n")
	rBusy, outBusy := envBusy.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rBusy.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	if rc := rBusy.RunTier("stage"); rc != 0 {
		t.Fatalf("busy sweep rc=%d, want 0\n%s", rc, outBusy.String())
	}
	busyEnvTxt, err := os.ReadFile(filepath.Join(latestLogDir(t, envBusy.stateDir), "env.txt"))
	if err != nil || !strings.Contains(string(busyEnvTxt), "remote_linux_sweep=skipped-busy") {
		t.Fatalf("env.txt missing remote_linux_sweep=skipped-busy: err=%v\n%s", err, busyEnvTxt)
	}

	// 4. closeSSHControlMaster must preserve socket on -O check timeout, removing only when forceRemove=true.
	ctlDir := t.TempDir()
	ctlSock := filepath.Join(ctlDir, "live.ctl")
	if err := os.WriteFile(ctlSock, []byte("sock"), 0o600); err != nil {
		t.Fatal(err)
	}
	timeoutSSH := filepath.Join(ctlDir, "ssh")
	if err := os.WriteFile(timeoutSSH, []byte("#!/usr/bin/env bash\nif [[ \" $* \" == *\" -O exit \"* ]]; then exit 1; fi\nif [[ \" $* \" == *\" -O check \"* ]]; then exec sleep 3; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	closeSSHControlMaster(timeoutSSH, "ambi-vps", ctlSock, false)
	if _, err := os.Stat(ctlSock); err != nil {
		t.Fatalf("closeSSHControlMaster unlinked live socket on -O check timeout: %v", err)
	}
	closeSSHControlMaster(timeoutSSH, "ambi-vps", ctlSock, true)
	if _, err := os.Stat(ctlSock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closeSSHControlMaster forceRemove=true did not unlink socket: %v", err)
	}

	// 5. appendRemoteEnvReport writes separate non-overwriting sections per stepName.
	envLogDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(envLogDir, "env.txt"), []byte("# test-env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tEnv := &remoteTask{
		cfg:        remoteLinuxConfig{Host: "ambi-vps", Root: "/var/lib/ambi-ci", Fallback: "local"},
		groups:     []string{"x11"},
		sweepState: remoteSweepClean,
		treeHash:   "deadbeef",
	}
	appendRemoteEnvReport(envLogDir, "gui-if-touched", tEnv, remoteOutcome{class: remoteOutcomePass})
	appendRemoteEnvReport(envLogDir, "gui", tEnv, remoteOutcome{class: remoteOutcomeTestFail, rc: 1})
	multiEnv, err := os.ReadFile(filepath.Join(envLogDir, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(multiEnv), "# remote-linux (gui-if-touched)") ||
		!strings.Contains(string(multiEnv), "# remote-linux (gui)") ||
		!strings.Contains(string(multiEnv), "remote_linux_class=pass") ||
		!strings.Contains(string(multiEnv), "remote_linux_class=test_fail") {
		t.Fatalf("multi-step env.txt sections corrupted:\n%s", multiEnv)
	}
}

func TestRemoteR3EdgeCasesAndFixes(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. P1-4: --arch= empty value and -- followed by option-like args must not offload remotely.
	planDir := t.TempDir()
	scriptPath := filepath.Join(planDir, "scripts", "linux", "container-test.sh")
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env bash\ncase \"${1:-}\" in\n  --arch) shift 2 ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, cmdLine := range []string{
		"scripts/linux/container-test.sh --arch= x11",
		`scripts/linux/container-test.sh --arch "" x11`,
		"scripts/linux/container-test.sh -- --arch=arm64",
		"scripts/linux/container-test.sh -- -v",
	} {
		cfg, err := LoadConfig(DefaultManifest(), []string{
			"HOME=" + planDir,
			"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(planDir, "none"),
			"AMBI_TEST_STATE_DIR=" + filepath.Join(planDir, "state"),
			"AMBI_TEST_REMOTE_LINUX=ambi-vps",
			"AMBI_TEST_GUI_LINUX=" + cmdLine,
		})
		if err != nil {
			t.Fatalf("LoadConfig(%s): %v", cmdLine, err)
		}
		r, _ := NewRunner(DefaultManifest(), cfg, planDir, io.Discard, io.Discard)
		p := r.resolveLinuxGUIPlan(planDir, true, []string{"internal/platform/x11/w.go"}, false, GUIPlan{})
		if !p.enabled || p.useRemote {
			t.Fatalf("command %q must remain local and not offload remotely: %+v", cmdLine, p)
		}
	}

	// 2. P1-3: Any byte difference in snapshot manifest.go (e.g. extra DownloadURL or byte edit) disables fast path.
	akPkg, ok := nativedeps.Lookup("accesskit", "linux/amd64")
	if !ok {
		t.Fatal("missing compiled accesskit linux/amd64 package")
	}
	driftEnv := newFakeRemoteEnv(t)
	driftEnv.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	driftedManifest := append(slices.Clone(nativedeps.ManifestSource), []byte("\n// DownloadURL: \"https://example.invalid/extra.txt\"\n")...)
	driftEnv.commitFile("internal/nativedeps/manifest.go", string(driftedManifest))
	fastPkgFile := filepath.Join(driftEnv.remoteRoot, "deps-cache", akPkg.Component, akPkg.Version, filepath.Base(akPkg.Archive.URL))
	if err := os.MkdirAll(filepath.Dir(fastPkgFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPkgFile, []byte("cached"), 0o644); err != nil {
		t.Fatal(err)
	}
	hashMock := fmt.Sprintf("#!/usr/bin/env bash\ncase \"$1\" in\n  *.part) /usr/bin/shasum -a 256 \"$1\" ;;\n  *) printf '%%s  %%s\\n' %q \"$1\" ;;\nesac\n", strings.ToLower(akPkg.Archive.SHA256))
	for _, cmdName := range []string{"sha256sum", "shasum"} {
		if err := os.WriteFile(filepath.Join(driftEnv.remoteBin, cmdName), []byte(hashMock), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var driftDLCalls atomic.Int32
	rDrift, outDrift := driftEnv.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rDrift.ProbeHost = func(Host) (bool, string) { return true, "" }
	rDrift.ExecStep = func(_ string, _ []string, _ io.Writer, _ []string) int { return 0 }
	rDrift.remoteHooks.listNativeDepsFn = func(context.Context, string) ([]nativeDepListEntry, error) {
		return []nativeDepListEntry{{
			Component: akPkg.Component, Target: akPkg.Target, Version: akPkg.Version,
			ArchiveURL: akPkg.Archive.URL, ArchiveSHA256: akPkg.Archive.SHA256,
		}}, nil
	}
	rDrift.remoteHooks.downloadNativeDepsFn = func(_ context.Context, _ string, dlOut string) error {
		driftDLCalls.Add(1)
		p := filepath.Join(dlOut, akPkg.Component, akPkg.Version, filepath.Base(akPkg.Archive.URL))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte("from-snapshot-slow-path"), 0o644)
	}
	if rc := rDrift.RunTier("stage"); rc != 0 {
		t.Fatalf("drifted manifest run rc=%d, want 0\n%s", rc, outDrift.String())
	}
	if driftDLCalls.Load() != 1 {
		t.Fatalf("drifted snapshot manifest unexpectedly bypassed slow path: dlCalls=%d, want 1", driftDLCalls.Load())
	}

	// 3. P1-2: Prestarted task still gets stopAndWait() + env.txt report when stepCtx is already expired.
	expEnv := newFakeRemoteEnv(t)
	expEnv.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	if err := os.WriteFile(expEnv.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	rExp, outExp := expEnv.newRunner()
	rExp.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	expLogDir := t.TempDir()
	expEnvPath := filepath.Join(expLogDir, "env.txt")
	if err := os.WriteFile(expEnvPath, []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	expTask, err := rExp.newRemoteTask("exp-prestart", expEnv.repo, expEnv.repo, "", expLogDir, 5*time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var expCleanups cleanupStack
	expTask.start(context.Background(), &expCleanups)
	waitStarted := time.Now()
	for time.Since(waitStarted) < 10*time.Second {
		if b, _ := os.ReadFile(expEnv.startedLog); strings.Contains(string(b), "exp-prestart-linux-gui-amd64.service") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancelledStepCtx, cancelStep := context.WithCancel(context.Background())
	cancelStep()
	stepCtxExp := &stepContext{
		ctx:      cancelledStepCtx,
		session:  "exp-prestart",
		tier:     TierStage,
		workDir:  expEnv.repo,
		logDir:   expLogDir,
		hasBase:  true,
		changed:  []string{"internal/platform/x11/x11_linux_test.go"},
		cleanups: &expCleanups,
		remote:   expTask,
	}
	if rc := rExp.runGUITargets(stepCtxExp, "gui-if-touched", []string{"linux"}, true, GUIPlan{}, outExp); rc != 1 {
		t.Fatalf("expired stepCtx runGUITargets rc=%d, want 1\n%s", rc, outExp.String())
	}
	expCleanups.runAll()
	if stopped, _ := os.ReadFile(expEnv.stoppedLog); !strings.Contains(string(stopped), "exp-prestart-linux-gui-amd64.service") {
		t.Fatalf("expired stepCtx did not stop prestarted unit:\n%s", stopped)
	}
	if data, err := os.ReadFile(expEnvPath); err != nil || !strings.Contains(string(data), "remote_linux_host=ambi-vps") || !strings.Contains(string(data), "remote_linux_class=cancelled") {
		t.Fatalf("expired stepCtx did not record env.txt report: err=%v\n%s", err, data)
	}

	// 4. P1-2: Multi-step mismatch stops abandoned prestarted task and starts matching groups.
	multiEnv := newFakeRemoteEnv(t)
	multiEnv.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	rMulti, outMulti := multiEnv.newRunner()
	rMulti.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	multiLogDir := t.TempDir()
	multiEnvPath := filepath.Join(multiLogDir, "env.txt")
	if err := os.WriteFile(multiEnvPath, []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Prestart task with x11 only (simulating prestart from earlier gui-if-touched),
	// then pass into unnarrowed "gui" expecting ["all"].
	x11PreTask, err := rMulti.newRemoteTask("pre-x11-only", multiEnv.repo, multiEnv.repo, "", multiLogDir, 5*time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(multiEnv.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	var multiCleanups cleanupStack
	x11PreTask.start(context.Background(), &multiCleanups)
	waitPre := time.Now()
	for time.Since(waitPre) < 10*time.Second {
		if b, _ := os.ReadFile(multiEnv.startedLog); strings.Contains(string(b), "pre-x11-only-linux-gui-amd64.service") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := os.WriteFile(multiEnv.behavior, []byte("pass"), 0o644); err != nil {
		t.Fatal(err)
	}
	stepCtxMulti := &stepContext{
		ctx:      context.Background(),
		session:  "gui-all-fresh",
		tier:     TierStage,
		workDir:  multiEnv.repo,
		logDir:   multiLogDir,
		hasBase:  true,
		changed:  []string{"internal/platform/x11/win_linux.go"},
		cleanups: &multiCleanups,
		remote:   x11PreTask,
	}
	if rc := rMulti.runGUITargets(stepCtxMulti, "gui", []string{"linux"}, false, GUIPlan{}, outMulti); rc != 0 {
		t.Fatalf("mismatched prestart group recovery rc=%d, want 0\n%s", rc, outMulti.String())
	}
	multiCleanups.runAll()
	if stopped, _ := os.ReadFile(multiEnv.stoppedLog); !strings.Contains(string(stopped), "pre-x11-only-linux-gui-amd64.service") {
		t.Fatalf("mismatched x11 prestart was not stopped:\n%s", stopped)
	}
	if !strings.Contains(outMulti.String(), "args=--arch amd64 all") {
		t.Fatalf("replacement gui run did not use groups=[all]:\n%s", outMulti.String())
	}
	if data, _ := os.ReadFile(multiEnvPath); !strings.Contains(string(data), "# remote-linux (gui-prestarted)") || !strings.Contains(string(data), "# remote-linux (gui)") {
		t.Fatalf("env.txt missing abandoned prestart + replacement gui sections:\n%s", data)
	}

	// 5. P2-3: Sweep stopping leftovers + hitting run.lock busy preserves BOTH leftovers and skipped-busy.
	swMix := parseSweepOutput("sweep: stopped stale unit ambi-test-s1-linux-gui.service (system, session=s1, age=900s)\nsweep: summary stale_units=1 orphan_containers=0\nsweep: skipped container, runs, refs, image, and Go build cache cleanup (run.lock busy)\n")
	if !swMix.hasLeftovers || !swMix.skippedBusy || !strings.Contains(swMix.summary, "skipped-busy") || !strings.Contains(swMix.summary, "stale_units=1") {
		t.Fatalf("parseSweepOutput mixed leftovers+busy = %+v", swMix)
	}
	mixEnv := newFakeRemoteEnv(t)
	mixEnv.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	mixEnv.setSweepScript("#!/usr/bin/env bash\necho \"sweep: stopped stale unit ambi-test-s1-linux-gui.service (system, session=s1, age=900s)\"\necho \"sweep: summary stale_units=1 orphan_containers=0\"\necho \"sweep: skipped container cleanup (run.lock busy)\"\n")
	rMix, outMix := mixEnv.newRunner("AMBI_TEST_STEPS=gui-if-touched")
	rMix.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	if rc := rMix.RunTier("stage"); rc != 0 {
		t.Fatalf("mixed sweep rc=%d, want 0\n%s", rc, outMix.String())
	}
	if mixEnvTxt, err := os.ReadFile(filepath.Join(latestLogDir(t, mixEnv.stateDir), "env.txt")); err != nil ||
		!strings.Contains(string(mixEnvTxt), "remote_linux_sweep=遗留 stale_units=1 orphan_containers=0") ||
		!strings.Contains(string(mixEnvTxt), "skipped-busy") {
		t.Fatalf("env.txt did not preserve both leftovers and skipped-busy: err=%v\n%s", err, mixEnvTxt)
	}

	// 6. P2-4: Local reproduce line forwards AMBI_LINUX_WPE_IMAGE, redacts sensitive paths/IPs,
	// and appendRemoteEnvReport appends without overwriting repeated same-name steps (AMBI_TEST_STEPS="gui gui").
	wpeCfg, err := LoadConfig(DefaultManifest(), []string{
		"HOME=" + planDir,
		"AMBI_TEST_LOCAL_CONFIG=" + filepath.Join(planDir, "none"),
		"AMBI_TEST_STATE_DIR=" + filepath.Join(planDir, "state"),
		"AMBI_LINUX_WPE_IMAGE=192.0.2.50:5000/wpe:2.56",
	})
	if err != nil {
		t.Fatal(err)
	}
	rWPE, _ := NewRunner(DefaultManifest(), wpeCfg, planDir, io.Discard, io.Discard)
	repro := formatRemoteReproduceLines(&remoteTask{
		runner:      rWPE,
		cfg:         remoteLinuxConfig{Host: "ambi-vps", Root: "/Users/alice/ci"},
		worktreeKey: "wt1234",
		groups:      []string{"wpe"},
	})
	if strings.Contains(repro, "/Users/alice") || strings.Contains(repro, "192.0.2.50") ||
		!strings.Contains(repro, "/[REDACTED_HOME]/ci") ||
		!strings.Contains(repro, "reproduce locally (colima):\n  env AMBI_LINUX_WPE_IMAGE='[REDACTED_IP]:5000/wpe:2.56' scripts/linux/container-test.sh wpe") {
		t.Fatalf("unexpected sanitized reproduce lines:\n%s", repro)
	}

	dupLogDir := t.TempDir()
	dupEnvPath := filepath.Join(dupLogDir, "env.txt")
	if err := os.WriteFile(dupEnvPath, []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dupTask := &remoteTask{cfg: remoteLinuxConfig{Host: "ambi-vps", Root: "/var/lib/ambi-ci"}, groups: []string{"all"}, sweepState: remoteSweepClean}
	appendRemoteEnvReport(dupLogDir, "gui", dupTask, remoteOutcome{class: remoteOutcomePass})
	appendRemoteEnvReport(dupLogDir, "gui", dupTask, remoteOutcome{class: remoteOutcomeTestFail, rc: 1})
	dupData, err := os.ReadFile(dupEnvPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(dupData), "# remote-linux (gui)") != 2 {
		t.Fatalf("repeated same-name step overwrote prior section:\n%s", dupData)
	}
}

func TestRemoteR4PrestartEarlyExitAndReplacementUniqueSession(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	// 1. P1-1: Early exit before attaching prestarted task (e.g. lock acquisition failure under
	// AMBI_TEST_KEEP_GOING=1 or expired stepCtx deadline) stops the prestarted remote unit
	// immediately and writes an env.txt report without leaking into subsequent steps.
	envKeep := newFakeRemoteEnv(t)
	envKeep.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	if err := os.WriteFile(envKeep.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(envKeep.stateDir, "gui.lock")
	var heldLock *ExclusiveLock
	releaseHeldLock := func() {
		if heldLock != nil {
			heldLock.Release()
			heldLock = nil
		}
	}
	defer releaseHeldLock()

	rKeep, outKeep := envKeep.newRunner(
		"AMBI_TEST_STEPS=notify gui-if-touched race",
		"AMBI_TEST_KEEP_GOING=1",
		"AMBI_TEST_LOCK_WAIT=0",
	)
	rKeep.Stdout = &lockFailReleaseWriter{
		base:    outKeep,
		match:   "gui: exclusive lock ",
		onMatch: releaseHeldLock,
	}
	rKeep.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	sawStoppedMidTier := false
	rKeep.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
		switch filepath.Base(argv[0]) {
		case "verify-notify.sh":
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if data, err := os.ReadFile(envKeep.startedLog); err == nil && strings.Contains(string(data), "-linux-gui-amd64.service") {
					var err error
					heldLock, err = AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), StartedAt: "now"}, 0, io.Discard)
					if err != nil {
						t.Fatalf("acquire lock after prestart launch: %v", err)
					}
					return 0
				}
				time.Sleep(15 * time.Millisecond)
			}
			t.Fatalf("prestarted remote unit did not launch during notify")
		case "check.sh":
			// Subsequent step runs while RunTier is still active: prestart unit MUST already be stopped.
			if stopped, _ := os.ReadFile(envKeep.stoppedLog); strings.Contains(string(stopped), "-linux-gui-amd64.service") {
				sawStoppedMidTier = true
			} else {
				t.Fatalf("prestarted unit still running during subsequent step after lock-fail early exit; stopped=%q", stopped)
			}
			return 0
		}
		return 0
	}
	if rc := rKeep.RunTier("stage"); rc != 1 {
		t.Fatalf("keep-going lock-fail rc=%d, want 1\n%s", rc, outKeep.String())
	}
	if !sawStoppedMidTier {
		t.Fatalf("subsequent step did not observe stopped prestart unit")
	}
	keepEnvData, err := os.ReadFile(filepath.Join(latestLogDir(t, envKeep.stateDir), "env.txt"))
	if err != nil || !strings.Contains(string(keepEnvData), "# remote-linux (gui-if-touched)") || !strings.Contains(string(keepEnvData), "remote_linux_class=cancelled") {
		t.Fatalf("lock-fail early exit missing env.txt report: err=%v\n%s", err, keepEnvData)
	}

	// Also verify expired context.WithDeadline before lock stops prestarted unit & writes env.txt.
	envDl := newFakeRemoteEnv(t)
	envDl.commitFile("internal/platform/x11/x11_linux_test.go", "package x11\n")
	if err := os.WriteFile(envDl.behavior, []byte("hold_until_stopped"), 0o644); err != nil {
		t.Fatal(err)
	}
	rDl, outDl := envDl.newRunner()
	rDl.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	dlLogDir := t.TempDir()
	dlEnvPath := filepath.Join(dlLogDir, "env.txt")
	if err := os.WriteFile(dlEnvPath, []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dlTask, err := rDl.newRemoteTask("dl-early-pre", envDl.repo, envDl.repo, "", dlLogDir, 5*time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	var dlCleanups cleanupStack
	dlTask.start(context.Background(), &dlCleanups)
	dlWait := time.Now()
	for time.Since(dlWait) < 10*time.Second {
		if b, _ := os.ReadFile(envDl.startedLog); strings.Contains(string(b), "dl-early-pre-linux-gui-amd64.service") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	dlStepCtx := &stepContext{
		ctx:      expiredCtx,
		session:  "shared-ctx-sess",
		tier:     TierStage,
		workDir:  envDl.repo,
		logDir:   dlLogDir,
		hasBase:  true,
		changed:  []string{"internal/platform/x11/x11_linux_test.go"},
		cleanups: &dlCleanups,
		remote:   dlTask,
	}
	if rc := rDl.runGUITargets(dlStepCtx, "gui-if-touched", []string{"linux"}, true, GUIPlan{}, outDl); rc != 1 {
		t.Fatalf("expired deadline runGUITargets rc=%d, want 1\n%s", rc, outDl.String())
	}
	dlCleanups.runAll()
	if stopped, _ := os.ReadFile(envDl.stoppedLog); !strings.Contains(string(stopped), "dl-early-pre-linux-gui-amd64.service") {
		t.Fatalf("expired deadline did not stop prestarted unit:\n%s", stopped)
	}
	if data, err := os.ReadFile(dlEnvPath); err != nil || !strings.Contains(string(data), "remote_linux_class=cancelled") {
		t.Fatalf("expired deadline did not write env.txt: err=%v\n%s", err, data)
	}

	// 2. P1-2: Replacing an abandoned x11 prestart with an explicit gui ["all"] task allocates a distinct
	// remote session ID, so even if `systemctl stop` of the abandoned unit fails and reusing the same
	// unit name would hit "already exists" (and falsely collect abandoned x11 PASS), replacement runs cleanly.
	envRep := newFakeRemoteEnv(t)
	envRep.commitFile("internal/platform/x11/win_linux.go", "package x11\n")

	sharedCtxSess := "ambi-test-shared-collision-sess"
	preUnitName := fmt.Sprintf("ambi-test-%s-linux-gui-amd64.service", sharedCtxSess)
	preUnitDir := filepath.Join(envRep.remoteRoot, "units", preUnitName)
	preRunsDir := filepath.Join(envRep.remoteRoot, "runs", sharedCtxSess)
	for _, d := range []string{preUnitDir, preRunsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Seed abandoned x11 unit state as PASS (rc=0) in remote unit/runs dirs.
	for k, v := range map[string]string{
		filepath.Join(preUnitDir, "state"):          "inactive\n",
		filepath.Join(preUnitDir, "result"):         "success\n",
		filepath.Join(preUnitDir, "exec_status"):    "0\n",
		filepath.Join(preRunsDir, "rc"):             "0\n",
		filepath.Join(preRunsDir, "lock.acquired"):  "",
		filepath.Join(preRunsDir, "unit.started"):   "",
		filepath.Join(preRunsDir, "systemd.result"): "SERVICE_RESULT=success\nEXIT_CODE=exited\nEXIT_STATUS=0\n",
		filepath.Join(preRunsDir, "linux-gui.log"):  "container-test: x11 passed\n",
	} {
		if err := os.WriteFile(k, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	wrapDir := t.TempDir()
	wrapSSH := filepath.Join(wrapDir, "ssh")
	wrapBody := fmt.Sprintf(`#!/usr/bin/env bash
last=""
for a in "$@"; do
  last=$a
  case "$a" in
    -O) exec %q "$@" ;;
  esac
done
if [[ $last != "bash -s" ]]; then exec %q "$@"; fi
stdin_tmp=$(mktemp)
cat > "$stdin_tmp"
if grep -q "stop" "$stdin_tmp" && grep -q %q "$stdin_tmp"; then
  rm -f "$stdin_tmp"
  exit 1
fi
if grep -q 'SRUN --unit=' "$stdin_tmp" && grep -q %q "$stdin_tmp"; then
  echo "Unit %s already exists." >&2
  rm -f "$stdin_tmp"
  exit 1
fi
exec %q "$@" < "$stdin_tmp"
`, filepath.Join(envRep.mockBin, "ssh"), filepath.Join(envRep.mockBin, "ssh"), preUnitName, preUnitName, preUnitName, filepath.Join(envRep.mockBin, "ssh"))
	if err := os.WriteFile(wrapSSH, []byte(wrapBody), 0o755); err != nil {
		t.Fatal(err)
	}

	// Make the replacement ["all"] run deterministically FAIL (fail1), so any accidental reuse of
	// preUnitName would falsely return PASS (0) from abandoned x11 state instead of 1.
	if err := os.WriteFile(envRep.behavior, []byte("fail1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rRep, outRep := envRep.newRunner()
	rRep.remoteHooks.sshBin = wrapSSH
	rRep.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	repLogDir := t.TempDir()
	repEnvPath := filepath.Join(repLogDir, "env.txt")
	if err := os.WriteFile(repEnvPath, []byte("# env\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	abandonedTask, err := rRep.newRemoteTask(sharedCtxSess, envRep.repo, envRep.repo, "", repLogDir, 5*time.Minute, []string{"x11"}, false)
	if err != nil {
		t.Fatal(err)
	}
	abandonedTask.outcome = remoteOutcome{class: remoteOutcomePass, rc: 0}
	abandonedTask.phase = remotePhaseDone
	close(abandonedTask.doneCh)
	var repCleanups cleanupStack
	repStepCtx := &stepContext{
		ctx:      context.Background(),
		session:  sharedCtxSess,
		tier:     TierStage,
		workDir:  envRep.repo,
		logDir:   repLogDir,
		hasBase:  true,
		changed:  []string{"internal/platform/x11/win_linux.go"},
		cleanups: &repCleanups,
		remote:   abandonedTask,
	}
	if rc := rRep.runGUITargets(repStepCtx, "gui", []string{"linux"}, false, GUIPlan{}, outRep); rc != 1 {
		t.Fatalf("replacement gui run returned rc=%d (reused abandoned x11 PASS or wrong status), want 1\n%s", rc, outRep.String())
	}
	repCleanups.runAll()
	if !strings.Contains(outRep.String(), "groups=all") || strings.Contains(outRep.String(), "already exists") {
		t.Fatalf("replacement did not execute independent groups=all unit:\n%s", outRep.String())
	}
	unitDirs, _ := filepath.Glob(filepath.Join(envRep.remoteRoot, "units", "ambi-test-*-linux-gui-amd64.service"))
	if len(unitDirs) < 2 {
		t.Fatalf("expected distinct unit dir for replacement run alongside abandoned %s, got %v", preUnitName, unitDirs)
	}
	if b, err := os.ReadFile(repEnvPath); err != nil || !strings.Contains(string(b), "# remote-linux (gui-prestarted)") || !strings.Contains(string(b), "# remote-linux (gui)") {
		t.Fatalf("missing abandoned/replacement env.txt blocks: err=%v\n%s", err, b)
	}
}

var _ = errors.Is

type lockFailReleaseWriter struct {
	base    io.Writer
	match   string
	onMatch func()
	fired   bool
}

func (w *lockFailReleaseWriter) Write(p []byte) (int, error) {
	if !w.fired && strings.Contains(string(p), w.match) {
		w.fired = true
		if w.onMatch != nil {
			w.onMatch()
		}
	}
	return w.base.Write(p)
}

func waitForStartedUnit(t *testing.T, startedLog string, timeout time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(startedLog); err == nil && strings.Contains(string(data), "-linux-gui-amd64.service") {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func waitForRemoteUnitStarted(t *testing.T, task *remoteTask, startedLog, unit string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(startedLog); err == nil && strings.Contains(string(data), unit) {
			return
		}
		select {
		case <-task.doneCh:
			if data, err := os.ReadFile(startedLog); err == nil && strings.Contains(string(data), unit) {
				return
			}
			task.mu.Lock()
			out := task.outcome
			task.mu.Unlock()
			t.Fatalf("remote task %s exited before unit %s started: class=%s rc=%d note=%q", task.session, unit, out.class, out.rc, out.note)
		case <-t.Context().Done():
			t.Fatalf("test context ended before unit %s started: %v", unit, t.Context().Err())
		case <-ticker.C:
		}
	}
}

func TestRemotePrestartAfterIndex(t *testing.T) {
	t.Parallel()
	m := DefaultManifest()
	cases := []struct {
		name  string
		steps []string
		want  remotePrestartSchedule
	}{
		{"bench_before_gui", []string{"daily-status", "bench", "race-if-touched", "gui-if-touched"}, remotePrestartSchedule{mode: remotePrestartAfterIndex, afterIndex: 1}},
		{"no_local_excl_before_gui", []string{"notify", "gui-if-touched"}, remotePrestartSchedule{mode: remotePrestartBeforeLoop}},
		{"gui_first", []string{"gui-if-touched", "bench"}, remotePrestartSchedule{mode: remotePrestartNone}},
		{"multiple_local_excl_before_gui", []string{"bench", "profile-overhead", "race-if-touched", "gui-if-touched"}, remotePrestartSchedule{mode: remotePrestartAfterIndex, afterIndex: 1}},
		{"no_gui", []string{"daily-status", "bench", "race-if-touched"}, remotePrestartSchedule{mode: remotePrestartNone}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := planRemotePrestart(m, tc.steps); got != tc.want {
				t.Fatalf("planRemotePrestart(%v) = %+v, want %+v", tc.steps, got, tc.want)
			}
		})
	}
}

func TestRemotePrestartDelayedAfterLocalExclusiveSteps(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh")
	}

	assertNotStartedYet := func(t *testing.T, startedLog, label string) {
		t.Helper()
		time.Sleep(80 * time.Millisecond)
		if data, err := os.ReadFile(startedLog); err == nil && strings.Contains(string(data), "-linux-gui-amd64.service") {
			t.Fatalf("remote prestart launched prematurely during %s:\n%s", label, data)
		}
	}

	// 1. [daily-status, bench, race-if-touched, gui-if-touched]: prestart waits
	// until bench returns, then launches before race-if-touched runs.
	t.Run("after_bench_before_race", func(t *testing.T) {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		r, out := env.newRunner("AMBI_TEST_STEPS=daily-status bench race-if-touched gui-if-touched")
		r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		var events []string
		r.RunBenchFunc = func(_, _ string, _ []string, _ string, _ io.Writer) int {
			assertNotStartedYet(t, env.startedLog, "bench")
			events = append(events, "bench")
			return 0
		}
		r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			if filepath.Base(argv[0]) == "check.sh" {
				if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
					t.Fatalf("remote prestart did not launch before race-if-touched")
				}
				events = append(events, "race-if-touched")
			}
			return 0
		}
		if rc := r.RunTier("stage"); rc != 2 {
			// daily-status reports attention (2) with no prior daily record.
			t.Fatalf("rc=%d, want 2\n%s", rc, out.String())
		}
		if !slices.Equal(events, []string{"bench", "race-if-touched"}) {
			t.Fatalf("events = %v, want [bench race-if-touched]", events)
		}
		envData, err := os.ReadFile(filepath.Join(latestLogDir(t, env.stateDir), "env.txt"))
		if err != nil || !strings.Contains(string(envData), "remote_linux_class=pass") {
			t.Fatalf("expected prestart started with rootCtx to finish pass, err=%v\n%s", err, envData)
		}
	})

	// 2. [notify, gui-if-touched]: without a preceding local Exclusive step,
	// prestart still launches before the loop starts.
	t.Run("no_preceding_local_exclusive", func(t *testing.T) {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		r, out := env.newRunner("AMBI_TEST_STEPS=notify gui-if-touched")
		r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		sawPrestart := false
		r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			if filepath.Base(argv[0]) == "verify-notify.sh" {
				if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
					t.Fatalf("remote prestart did not launch before notify")
				}
				sawPrestart = true
			}
			return 0
		}
		if rc := r.RunTier("stage"); rc != 0 {
			t.Fatalf("rc=%d, want 0\n%s", rc, out.String())
		}
		if !sawPrestart {
			t.Fatalf("notify hook did not run")
		}
	})

	// 3. KEEP_GOING=0 and bench returns 1: prestart never triggers.
	t.Run("keep_going_0_bench_fail_skips_prestart", func(t *testing.T) {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		r, out := env.newRunner("AMBI_TEST_STEPS=daily-status bench race-if-touched gui-if-touched", "AMBI_TEST_KEEP_GOING=0")
		r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		r.RunBenchFunc = func(_, _ string, _ []string, _ string, _ io.Writer) int {
			return 1
		}
		r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			t.Fatalf("unexpected step execution after bench failed with KEEP_GOING=0: %v", argv)
			return 1
		}
		if rc := r.RunTier("stage"); rc != 1 {
			t.Fatalf("rc=%d, want 1\n%s", rc, out.String())
		}
		assertNotStartedYet(t, env.startedLog, "after failed bench")
	})

	// 4. [bench, profile-overhead, race-if-touched, gui-if-touched]: prestart waits
	// until the last preceding local Exclusive step (profile-overhead) returns.
	t.Run("after_last_local_exclusive", func(t *testing.T) {
		env := newFakeRemoteEnv(t)
		env.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
		r, out := env.newRunner("AMBI_TEST_STEPS=bench profile-overhead race-if-touched gui-if-touched")
		r.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
		var events []string
		r.RunBenchFunc = func(_, _ string, _ []string, _ string, _ io.Writer) int {
			assertNotStartedYet(t, env.startedLog, "bench")
			events = append(events, "bench")
			return 0
		}
		r.ExecStep = func(_ string, _ []string, _ io.Writer, argv []string) int {
			switch filepath.Base(argv[0]) {
			case "profile-selfcheck.sh":
				assertNotStartedYet(t, env.startedLog, "profile-overhead")
				events = append(events, "profile-overhead")
			case "check.sh":
				if !waitForStartedUnit(t, env.startedLog, 15*time.Second) {
					t.Fatalf("remote prestart did not launch after profile-overhead")
				}
				events = append(events, "race-if-touched")
			}
			return 0
		}
		if rc := r.RunTier("stage"); rc != 0 {
			t.Fatalf("rc=%d, want 0\n%s", rc, out.String())
		}
		if !slices.Equal(events, []string{"bench", "profile-overhead", "race-if-touched"}) {
			t.Fatalf("events = %v, want [bench profile-overhead race-if-touched]", events)
		}
	})
}

func TestClassifyRemoteUnitResultExit75AfterLockAcquired(t *testing.T) {
	t.Parallel()
	acquired := classifyRemoteUnitResult(remotePollResult{
		lockAcquired: true,
		hasRC:        true,
		rcVal:        remoteLockTimeoutExitCode,
	}, nil)
	if acquired.class != remoteOutcomeTestFail {
		t.Fatalf("acquired exit 75 class = %s, want %s", acquired.class, remoteOutcomeTestFail)
	}
	notAcquired := classifyRemoteUnitResult(remotePollResult{
		lockAcquired: false,
		hasRC:        true,
		rcVal:        remoteLockTimeoutExitCode,
	}, nil)
	if notAcquired.class != remoteOutcomeInfraFail {
		t.Fatalf("unacquired exit 75 class = %s, want %s", notAcquired.class, remoteOutcomeInfraFail)
	}
}

func TestRemoteTaskWaitContextTimeoutUnregistersCleanup(t *testing.T) {
	t.Parallel()
	var cleanups cleanupStack
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneCh := make(chan struct{})
	task := &remoteTask{
		phase:  remotePhaseRunning,
		ctx:    ctx,
		cancel: cancel,
		doneCh: doneCh,
	}
	task.unregCleanup = cleanups.push(func() { task.stopAndWait() })
	go func() {
		<-ctx.Done()
		close(doneCh)
	}()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer waitCancel()
	out := task.waitContext(waitCtx)
	if out.class != remoteOutcomeCancelled {
		t.Fatalf("waitContext class = %s, want cancelled", out.class)
	}
	cleanups.mu.Lock()
	remaining := len(cleanups.entries)
	cleanups.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("waitContext timeout left %d cleanup entries registered, want 0", remaining)
	}
}

func TestRemotePrestartPrepLockBusyAndRetry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || runtime.GOOS == "js" {
		t.Skip("requires unix mock ssh and flock")
	}

	// 1. prepareLocalPayload returns remoteOutcomePrepLockSkipped when LOCK_EX is held and wait=0.
	env := newFakeRemoteEnv(t)
	lockPath := filepath.Join(t.TempDir(), "prep.lock")
	exLock, err := AcquireLock(lockPath, true, LockMeta{PID: os.Getpid(), Step: "bench"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := env.newRunner("AMBI_TEST_LOCK_FILE="+lockPath, "AMBI_TEST_LOCK_WAIT=0")
	tSkip, err := r.newRemoteTask("prep-busy", env.repo, env.repo, "", t.TempDir(), time.Minute, []string{"x11"}, true)
	if err != nil {
		t.Fatal(err)
	}
	tSkip.ctx, tSkip.cancel = context.WithCancel(context.Background())
	defer tSkip.cancel()
	_, _, _, failOut := tSkip.prepareLocalPayload()
	if failOut == nil || failOut.class != remoteOutcomePrepLockSkipped {
		t.Fatalf("prepareLocalPayload under LOCK_EX = %+v, want prep_lock_skipped", failOut)
	}
	exLock.Release()

	// 2. runGUITargets drops already-skipped prestarted task, unregisters its cleanup, and retries with needsPrepLock=false.
	env2 := newFakeRemoteEnv(t)
	env2.commitFile("internal/platform/x11/win_linux.go", "package x11\n")
	r2, out2 := env2.newRunner("AMBI_TEST_LOCK_FILE="+filepath.Join(t.TempDir(), "gui2.lock"), "AMBI_TEST_LOCK_WAIT=0")
	r2.ProbeHost = func(h Host) (bool, string) { return h != HostLinux, "" }
	var cleanups2 cleanupStack
	skippedPre := &remoteTask{
		session: "pre-skip-done",
		groups:  []string{"all"},
		phase:   remotePhaseDone,
		outcome: remoteOutcome{class: remoteOutcomePrepLockSkipped, rc: 1, note: "busy"},
		doneCh:  make(chan struct{}),
	}
	close(skippedPre.doneCh)
	skippedPre.unregCleanup = cleanups2.push(func() {})
	ctx2 := &stepContext{
		ctx:      context.Background(),
		session:  "gui-sess-2",
		tier:     TierStage,
		workDir:  env2.repo,
		hasBase:  true,
		changed:  []string{"internal/platform/x11/win_linux.go"},
		logDir:   t.TempDir(),
		cleanups: &cleanups2,
		remote:   skippedPre,
	}
	if rc := r2.runGUITargets(ctx2, "gui", []string{"linux"}, false, GUIPlan{}, out2); rc != 0 {
		t.Fatalf("runGUITargets retry after skipped prestart rc=%d, want 0\n%s", rc, out2.String())
	}
	cleanups2.mu.Lock()
	rem2 := len(cleanups2.entries)
	cleanups2.mu.Unlock()
	if rem2 != 0 {
		t.Fatalf("expected skipped prestart cleanup to be unregistered, got %d remaining", rem2)
	}

	// 3. runRemoteGUITarget intercepts in-flight prep_lock_skipped before writing logs,
	// retries once with new session & needsPrepLock=false, and returns 0 with no stale log.
	env3 := newFakeRemoteEnv(t)
	r3, _ := env3.newRunner("AMBI_TEST_LOCK_FILE="+filepath.Join(t.TempDir(), "gui3.lock"), "AMBI_TEST_LOCK_WAIT=0")
	inFlightDone := make(chan struct{})
	inFlight := &remoteTask{
		session: "pre-inflight-skip",
		cfg:     resolveRemoteLinuxConfig(r3.Config),
		groups:  []string{"x11"},
		phase:   remotePhaseRunning,
		doneCh:  inFlightDone,
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		inFlight.mu.Lock()
		inFlight.outcome = remoteOutcome{class: remoteOutcomePrepLockSkipped, rc: 1, note: "STALE_SKIP_NOTE"}
		inFlight.phase = remotePhaseDone
		inFlight.mu.Unlock()
		close(inFlightDone)
	}()
	var o3 guiOutcome
	ctx3 := &stepContext{
		ctx:      context.Background(),
		session:  "gui-sess-3",
		tier:     TierStage,
		workDir:  env3.repo,
		logDir:   t.TempDir(),
		cleanups: &cleanupStack{},
	}
	tgt3 := guiTarget{
		osName:        "linux",
		isRemoteLinux: true,
		remotePlan:    linuxGUIPlan{useRemote: true, groups: []string{"x11"}},
		remoteTask:    inFlight,
	}
	if rc := r3.runRemoteGUITarget(ctx3, "gui", tgt3, &o3); rc != 0 {
		t.Fatalf("runRemoteGUITarget in-flight retry rc=%d, want 0\n%s", rc, o3.log.String())
	}
	if o3.remoteTask == nil || o3.remoteTask.session == "pre-inflight-skip" || o3.remoteTask.needsPrepLock {
		t.Fatalf("expected retry task with new session and needsPrepLock=false, got %+v", o3.remoteTask)
	}
	if strings.Contains(o3.log.String(), "STALE_SKIP_NOTE") {
		t.Fatalf("stale skip log leaked into retry outcome:\n%s", o3.log.String())
	}

	// 4. Cancelled ctx prevents retry in runRemoteGUITarget.
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	done4 := make(chan struct{})
	close(done4)
	skip4 := &remoteTask{
		session: "pre-cancel",
		phase:   remotePhaseDone,
		outcome: remoteOutcome{class: remoteOutcomePrepLockSkipped, rc: 1},
		doneCh:  done4,
	}
	var o4 guiOutcome
	ctx4 := &stepContext{ctx: cCtx, workDir: env3.repo, logDir: t.TempDir(), cleanups: &cleanupStack{}}
	tgt4 := guiTarget{osName: "linux", isRemoteLinux: true, remotePlan: linuxGUIPlan{useRemote: true, groups: []string{"x11"}}, remoteTask: skip4}
	if rc := r3.runRemoteGUITarget(ctx4, "gui", tgt4, &o4); rc != 1 || o4.remoteTask != skip4 {
		t.Fatalf("cancelled runRemoteGUITarget = (rc=%d task=%v), want (1, original)", rc, o4.remoteTask)
	}
}
