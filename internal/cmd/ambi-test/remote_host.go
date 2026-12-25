package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

const (
	defaultRemotePollInterval        = 10 * time.Second
	defaultRemoteReconnectMaxBackoff = 60 * time.Second
	defaultRemoteReconnectGrace      = 2 * time.Minute
	defaultRemotePrepareTimeout      = 30 * time.Minute
	defaultRemoteActionTimeout       = 30 * time.Second
	defaultRemoteStopTimeout         = 15 * time.Second
	defaultRemoteDepsChunkBytes      = 1 << 20
	remoteMinDiskMiB                 = 10240
	remoteMinPhysMemMiB              = 3072
	remoteMinMemPlusSwapMiB          = 5632
	maxSSHControlPathBytes           = 86
	remoteLockTimeoutExitCode        = 75
	maxGPUTestTimeout                = 1200 * time.Second
)

var systemTopLevelDirs = map[string]bool{
	"/bin":     true,
	"/boot":    true,
	"/dev":     true,
	"/etc":     true,
	"/home":    true,
	"/lib":     true,
	"/lib64":   true,
	"/opt":     true,
	"/proc":    true,
	"/root":    true,
	"/run":     true,
	"/sbin":    true,
	"/sys":     true,
	"/tmp":     true,
	"/usr":     true,
	"/var":     true,
	"/var/lib": true,
}

type nativeDepListEntry struct {
	Component     string `json:"component"`
	Target        string `json:"target"`
	Version       string `json:"version"`
	ArchiveURL    string `json:"archiveURL"`
	ArchiveSHA256 string `json:"archiveSHA256"`
}

type remoteLinuxHooks struct {
	sshBin               string
	pollInterval         time.Duration
	reconnectMaxBackoff  time.Duration
	reconnectGrace       time.Duration
	actionTimeout        time.Duration
	stopTimeout          time.Duration
	depsChunkBytes       int
	syncDepsFn           func(ctx context.Context, t *remoteTask) error
	listNativeDepsFn     func(ctx context.Context, workDir string) ([]nativeDepListEntry, error)
	downloadNativeDepsFn func(ctx context.Context, workDir, outDir string) error
}

func (r *Runner) now() time.Time {
	if r != nil && r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) remoteStepTimeout() time.Duration {
	if r == nil || r.Config == nil {
		return 0
	}
	d, err := ParseStepTimeout(r.Config.Get("AMBI_TEST_STEP_TIMEOUT"))
	if err != nil {
		return 0
	}
	return d
}

func (r *Runner) remoteHooksOrDefault() remoteLinuxHooks {
	h := remoteLinuxHooks{
		sshBin:              "ssh",
		pollInterval:        defaultRemotePollInterval,
		reconnectMaxBackoff: defaultRemoteReconnectMaxBackoff,
		reconnectGrace:      defaultRemoteReconnectGrace,
		actionTimeout:       defaultRemoteActionTimeout,
		stopTimeout:         defaultRemoteStopTimeout,
		depsChunkBytes:      defaultRemoteDepsChunkBytes,
	}
	if r != nil && r.remoteHooks != nil {
		if r.remoteHooks.sshBin != "" {
			h.sshBin = r.remoteHooks.sshBin
		}
		if r.remoteHooks.pollInterval > 0 {
			h.pollInterval = r.remoteHooks.pollInterval
		}
		if r.remoteHooks.reconnectMaxBackoff > 0 {
			h.reconnectMaxBackoff = r.remoteHooks.reconnectMaxBackoff
		}
		if r.remoteHooks.reconnectGrace > 0 {
			h.reconnectGrace = r.remoteHooks.reconnectGrace
		}
		if r.remoteHooks.actionTimeout > 0 {
			h.actionTimeout = r.remoteHooks.actionTimeout
		}
		if r.remoteHooks.stopTimeout > 0 {
			h.stopTimeout = r.remoteHooks.stopTimeout
		}
		if r.remoteHooks.depsChunkBytes > 0 {
			h.depsChunkBytes = r.remoteHooks.depsChunkBytes
		}
		h.syncDepsFn = r.remoteHooks.syncDepsFn
		h.listNativeDepsFn = r.remoteHooks.listNativeDepsFn
		h.downloadNativeDepsFn = r.remoteHooks.downloadNativeDepsFn
	}
	return h
}

type remoteLinuxConfig struct {
	Host     string
	Root     string
	Fallback string
}

func resolveRemoteLinuxConfig(cfg *Config) remoteLinuxConfig {
	if cfg == nil {
		return remoteLinuxConfig{
			Root:     DefaultRemoteLinuxRoot,
			Fallback: DefaultRemoteLinuxFallback,
		}
	}
	root := strings.TrimSpace(cfg.Get("AMBI_TEST_REMOTE_LINUX_ROOT"))
	if root == "" {
		root = DefaultRemoteLinuxRoot
	}
	fb := strings.TrimSpace(cfg.Get("AMBI_TEST_REMOTE_LINUX_FALLBACK"))
	if fb == "" {
		fb = DefaultRemoteLinuxFallback
	}
	return remoteLinuxConfig{
		Host:     strings.TrimSpace(cfg.Get("AMBI_TEST_REMOTE_LINUX")),
		Root:     root,
		Fallback: fb,
	}
}

func validateRemoteLinuxSettings(settings map[string]string) error {
	rawHost := settings["AMBI_TEST_REMOTE_LINUX"]
	if rawHost != "" {
		if err := validateRemoteHostAlias(rawHost); err != nil {
			return err
		}
		settings["AMBI_TEST_REMOTE_LINUX"] = strings.TrimSpace(rawHost)
	}
	cleanRoot, err := validateRemoteLinuxRoot(settings["AMBI_TEST_REMOTE_LINUX_ROOT"])
	if err != nil {
		return err
	}
	settings["AMBI_TEST_REMOTE_LINUX_ROOT"] = cleanRoot

	fb := strings.TrimSpace(settings["AMBI_TEST_REMOTE_LINUX_FALLBACK"])
	if fb != "local" && fb != "fail" {
		return fmt.Errorf("AMBI_TEST_REMOTE_LINUX_FALLBACK=%q: want local or fail", settings["AMBI_TEST_REMOTE_LINUX_FALLBACK"])
	}
	settings["AMBI_TEST_REMOTE_LINUX_FALLBACK"] = fb
	return nil
}

func validateRemoteHostAlias(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed != raw {
		return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (must not be empty or have leading/trailing spaces)")
	}
	if strings.HasPrefix(trimmed, "-") {
		return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (must not start with '-')")
	}
	if strings.ContainsAny(trimmed, "@:") {
		return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (use an SSH config alias, not user@host or IPv6/port)")
	}
	if _, err := netip.ParseAddr(strings.Trim(trimmed, "[]")); err == nil {
		return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (use an SSH config alias, not a literal IP address)")
	}
	allNum := true
	for _, seg := range strings.Split(trimmed, ".") {
		if seg == "" || strings.Contains(seg, "_") {
			allNum = false
			break
		}
		if _, err := strconv.ParseUint(seg, 0, 64); err != nil {
			allNum = false
			break
		}
	}
	if allNum {
		return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (use an SSH config alias, not a numeric/hex IP)")
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return errors.New("AMBI_TEST_REMOTE_LINUX: invalid host alias (only [A-Za-z0-9._-] allowed)")
		}
	}
	return nil
}

func validateLinuxContainerImage(raw string) error {
	if raw == "" {
		return nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed != raw || trimmed == "" || strings.HasPrefix(trimmed, "-") || len(trimmed) > 256 {
		return errors.New("AMBI_LINUX_WPE_IMAGE: invalid container image reference")
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '/' || c == '@' || c == '-'
		if !ok {
			return errors.New("AMBI_LINUX_WPE_IMAGE: invalid container image reference (disallowed character)")
		}
	}
	return nil
}

// parseGPUTestTimeout validates AMBI_GPU_TEST_TIMEOUT without trimming so
// surrounding or whitespace-only values are rejected.
func parseGPUTestTimeout(raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > maxGPUTestTimeout {
		return 0, fmt.Errorf("AMBI_GPU_TEST_TIMEOUT=%q: want a duration with 0 < d <= %s (without surrounding spaces)", raw, maxGPUTestTimeout)
	}
	return d, nil
}

func gpuTestTimeoutFromConfig(cfg *Config) (time.Duration, bool) {
	if cfg == nil {
		return 0, false
	}
	raw := configGetenv(cfg)("AMBI_GPU_TEST_TIMEOUT")
	if raw == "" {
		return 0, false
	}
	d, err := parseGPUTestTimeout(raw)
	if err != nil {
		return 0, false
	}
	return d, true
}

var (
	sanitizeIPv4Re     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	sanitizeIPv6Re     = regexp.MustCompile(`(?i)\[?(?:(?:[0-9a-f]{1,4}:)*::(?:[0-9a-f]{0,4}:?)*|(?:[0-9a-f]{1,4}:){3,}[0-9a-f]{1,4})(?:%[A-Za-z0-9_.-]+)?\]?`)
	sanitizeUserHostRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
	sanitizeKeyPathRe  = regexp.MustCompile(`(?i)\b(identity(?:\s*file)?|private\s+key|key(?:\s*file)?)\s*[:=]?\s*(?:[/~][^\s'"\]]+)`)
	sanitizeHomePathRe = regexp.MustCompile(`/(?:Users|home)/[^/\s'"\]]+`)
)

func sanitizeRemoteError(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return ""
	}
	s = sanitizeKeyPathRe.ReplaceAllString(s, "$1 [REDACTED_PATH]")
	s = sanitizeUserHostRe.ReplaceAllString(s, "[REDACTED_USER_HOST]")
	s = redactSensitiveValue(s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 512 {
		s = s[:509] + "..."
	}
	return s
}

func validateRemoteLinuxRoot(raw string) (string, error) {
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: must be a clean absolute path", raw)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == 0x7f || strings.ContainsRune("'\"\\%$`;|&<>()?*!#~", rune(c)) {
			return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: contains disallowed character %q", raw, c)
		}
	}
	if strings.Contains(raw, "//") {
		return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: contains empty path segments", raw)
	}
	trimmed := strings.TrimRight(raw, "/")
	if trimmed == "" {
		return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: refusing filesystem root '/'", raw)
	}
	for _, seg := range strings.Split(trimmed[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: disallowed '.' or '..' segment", raw)
		}
	}
	if systemTopLevelDirs[trimmed] {
		return "", fmt.Errorf("AMBI_TEST_REMOTE_LINUX_ROOT=%q: refusing top-level system directory", raw)
	}
	return trimmed, nil
}

type linuxGUIPlan struct {
	enabled          bool
	useRemote        bool
	addLocalArm64    bool
	nativeHitReason  string
	groups           []string
	localFallbackCmd []string
	localArm64Cmd    []string
	localDirectCmd   []string
}

func isRepoDefaultContainerTestCmd(bin string) bool {
	return filepath.ToSlash(filepath.Clean(strings.TrimSpace(bin))) == "scripts/linux/container-test.sh"
}

func workDirContainerTestSupportsArch(workDir string) bool {
	if workDir == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(workDir, "scripts", "linux", "container-test.sh"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return bytes.Contains(data, []byte("--arch)"))
}

func (r *Runner) resolveLinuxGUIPlan(workDir string, hasBase bool, changed []string, narrow bool, plan GUIPlan) linuxGUIPlan {
	cmdFields := r.Config.Fields("AMBI_TEST_GUI_LINUX")
	if len(cmdFields) == 0 {
		return linuxGUIPlan{}
	}
	if narrow {
		cmdFields = narrowLinuxGUICmd(cmdFields, plan, hasBase, changed, r.Config.Fields("AMBI_TEST_GUI_PATHS_LINUX"))
	}
	remoteCfg := resolveRemoteLinuxConfig(r.Config)
	if remoteCfg.Host == "" || !isRepoDefaultContainerTestCmd(cmdFields[0]) {
		return linuxGUIPlan{enabled: true, localDirectCmd: cmdFields}
	}

	_, remoteOK, groups := parseContainerTestArgs(cmdFields[1:])
	if !remoteOK || !workDirContainerTestSupportsArch(workDir) {
		return linuxGUIPlan{enabled: true, localDirectCmd: cmdFields}
	}
	if len(groups) == 0 {
		groups = []string{"all"}
	}
	fallbackCmd := append([]string{cmdFields[0]}, groups...)
	arm64Cmd := append([]string{cmdFields[0], "--arch", "arm64"}, groups...)
	nativeHit, nativeReason := touchesLinuxNativeLayer(hasBase, changed)

	return linuxGUIPlan{
		enabled:          true,
		useRemote:        true,
		addLocalArm64:    nativeHit,
		nativeHitReason:  nativeReason,
		groups:           groups,
		localFallbackCmd: fallbackCmd,
		localArm64Cmd:    arm64Cmd,
	}
}

func parseContainerTestArgs(args []string) (explicitArch string, remoteOK bool, groups []string) {
	remoteOK = true
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--arch":
			if i+1 >= len(args) {
				return "", false, nil
			}
			explicitArch = normalizeLinuxArch(args[i+1])
			if explicitArch == "" {
				return "", false, nil
			}
			i++
		case strings.HasPrefix(a, "--arch="):
			val := strings.TrimPrefix(a, "--arch=")
			if val == "" {
				return "", false, nil
			}
			explicitArch = normalizeLinuxArch(val)
		case a == "--":
			for _, rem := range args[i+1:] {
				if strings.HasPrefix(rem, "-") {
					return explicitArch, false, nil
				}
			}
			groups = append(groups, args[i+1:]...)
			return explicitArch, remoteOK && (explicitArch == "" || explicitArch == "amd64"), groups
		case strings.HasPrefix(a, "-"):
			return explicitArch, false, nil
		default:
			groups = append(groups, a)
		}
	}
	return explicitArch, remoteOK && (explicitArch == "" || explicitArch == "amd64"), groups
}

func normalizeLinuxArch(raw string) string {
	switch raw {
	case "amd64", "x86_64":
		return "amd64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return raw
	}
}

// touchesLinuxNativeLayer reports whether changed files touch native libraries,
// dependency tools, Linux Dockerfiles, container-test.sh, Go module files, or
// architecture-suffixed source files (ADR-098 §10 Q2 A).
func touchesLinuxNativeLayer(hasBase bool, changed []string) (bool, string) {
	if !hasBase {
		return true, "no base revision to compare with"
	}
	for _, f := range changed {
		if f == "" {
			continue
		}
		if strings.HasPrefix(f, "internal/nativedeps/") ||
			strings.HasPrefix(f, "cmd/ambi-dependencies/") ||
			f == "scripts/linux/container-test.sh" ||
			f == "go.mod" ||
			f == "go.sum" {
			return true, f
		}
		if strings.HasPrefix(f, "scripts/linux/") && strings.Contains(filepath.Base(f), "Dockerfile") {
			return true, f
		}
		if hasArchSourceSuffix(f) {
			return true, f
		}
	}
	return false, ""
}

func hasArchSourceSuffix(rel string) bool {
	if strings.HasPrefix(rel, "docs/") {
		return false
	}
	base := filepath.Base(rel)
	ext := filepath.Ext(base)
	if ext == "" || ext == ".md" {
		return false
	}
	stem := strings.TrimSuffix(base, ext)
	if ext == ".go" {
		stem = strings.TrimSuffix(stem, "_test")
	}
	return strings.HasSuffix(stem, "_arm64") || strings.HasSuffix(stem, "_amd64")
}

// expandContainerGroups mirrors scripts/linux/container-test.sh's deduplicated group expansion.
func expandContainerGroups(groups []string) []string {
	var out []string
	add := func(g string) {
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	for _, g := range groups {
		if g == "all" {
			for _, sub := range []string{"x11", "x11-wm", "wayland", "sway", "ime", "gpu"} {
				add(sub)
			}
			continue
		}
		add(g)
	}
	return out
}

func containerGroupTimeout(group string) time.Duration {
	switch group {
	case "x11", "wayland", "ime", "wayland-ime", "loads":
		return 1500 * time.Second
	case "sway":
		return 600 * time.Second
	case "x11-wm", "gpu", "wpe":
		return 1200 * time.Second
	default:
		return 1500 * time.Second
	}
}

// calcRemoteRuntimeMaxSec computes min(stepTimeout, sum(group timeouts) + 10m)
// as decided in ADR-098 §10 Q8 A.
func calcRemoteRuntimeMaxSec(groups []string, stepTimeout time.Duration) time.Duration {
	var total time.Duration
	for _, g := range expandContainerGroups(groups) {
		total += containerGroupTimeout(g)
	}
	if total == 0 {
		total = 1500 * time.Second
	}
	budget := total + 10*time.Minute
	if stepTimeout > 0 && stepTimeout < budget {
		budget = stepTimeout
	}
	if budget < time.Second {
		budget = time.Second
	}
	return budget.Round(time.Second)
}

func containerImageNeeds(groups []string) (needGUI, needIME bool) {
	for _, g := range expandContainerGroups(groups) {
		switch g {
		case "ime", "wayland-ime", "x11-wm":
			needIME = true
			needGUI = true
		case "x11", "wayland", "sway", "gpu", "loads":
			needGUI = true
		}
	}
	return needGUI, needIME
}

func readRepoFileAtCommit(ctx context.Context, workDir, commitHash, relPath string) ([]byte, error) {
	if commitHash != "" {
		out, err := runGitBytesWithEnv(ctx, workDir, nil, "show", commitHash+":"+filepath.ToSlash(relPath))
		if err == nil {
			return out, nil
		}
		// Distinguish git "does not exist in commit" from transient errors: fall back to disk
		// only if git repository metadata was unavailable.
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "does not exist in") || strings.Contains(msg, "exists on disk, but not in") {
			return nil, os.ErrNotExist
		}
	}
	return os.ReadFile(filepath.Join(workDir, filepath.FromSlash(relPath)))
}

func computeLinuxDockerfileDigests(ctx context.Context, workDir, commitHash string, groups []string) ([]string, error) {
	needGUI, needIME := containerImageNeeds(groups)
	if !needGUI && !needIME {
		return nil, nil
	}
	guiBytes, err := readRepoFileAtCommit(ctx, workDir, commitHash, "scripts/linux/gui.Dockerfile")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	guiSum := sha256.Sum256(guiBytes)
	guiDigest := hex.EncodeToString(guiSum[:])
	guiImg := "ambi-gui-linux-amd64:" + guiDigest

	var images []string
	if needGUI {
		images = append(images, guiImg)
	}
	if needIME {
		imeBytes, err := readRepoFileAtCommit(ctx, workDir, commitHash, "scripts/linux/ime.Dockerfile")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return images, nil
			}
			return nil, err
		}
		h := sha256.New()
		h.Write([]byte(guiDigest))
		h.Write([]byte{'\n'})
		h.Write(imeBytes)
		imeDigest := hex.EncodeToString(h.Sum(nil))
		images = append(images, "ambi-ime-linux-amd64:"+imeDigest)
	}
	return images, nil
}

type remoteOutcomeClass string

const (
	remoteOutcomePass            remoteOutcomeClass = "pass"
	remoteOutcomeAttention       remoteOutcomeClass = "attention"
	remoteOutcomeTestFail        remoteOutcomeClass = "test_fail"
	remoteOutcomeTimeout         remoteOutcomeClass = "timeout"
	remoteOutcomeOOM             remoteOutcomeClass = "oom"
	remoteOutcomeInfraFail       remoteOutcomeClass = "infra_fail"
	remoteOutcomeCancelled       remoteOutcomeClass = "cancelled"
	remoteOutcomePrepLockSkipped remoteOutcomeClass = "prep_lock_skipped"
)

type remoteOutcome struct {
	class        remoteOutcomeClass
	rc           int
	note         string
	summaryLines []string
	logFetchErr  error
	logSaveErr   error
	logSavedPath string
	fullLog      []byte
	fallbackUsed bool
	fallbackNote string
}

type remoteSweepState string

const (
	remoteSweepUnrun       remoteSweepState = "unrun"
	remoteSweepClean       remoteSweepState = "clean"
	remoteSweepLeftovers   remoteSweepState = "leftovers"
	remoteSweepSkippedBusy remoteSweepState = "skipped-busy"
	remoteSweepFailed      remoteSweepState = "failed"
)

type remoteTaskPhase int

const (
	remotePhasePending remoteTaskPhase = iota
	remotePhaseRunning
	remotePhaseDone
	remotePhaseCancelled
)

// remoteTask encapsulates the minimal SSOT state for an asynchronous remote Linux
// execution (pre-started after ResolveSteps or started on-demand in gui).
type remoteTask struct {
	runner        *Runner
	hooks         remoteLinuxHooks
	cfg           remoteLinuxConfig
	session       string
	workDir       string
	logDir        string
	stepTimeout   time.Duration
	lockWait      time.Duration
	needsPrepLock bool
	groups        []string

	worktreeKey string
	unit        string
	controlPath string
	controlDir  string

	mu             sync.Mutex
	phase          remoteTaskPhase
	activeUnit     string
	treeHash       string
	snapshotCommit string
	sweepState     remoteSweepState
	sweepLeftovers string
	prepared       bool
	outcome        remoteOutcome

	ctx          context.Context
	cancel       context.CancelFunc
	doneCh       chan struct{}
	unregCleanup func()
}

func (r *Runner) maybeStartRemoteLinuxPrestart(rootCtx context.Context, stepTimeout time.Duration, steps []string, ctx *stepContext) {
	remoteCfg := resolveRemoteLinuxConfig(r.Config)
	if remoteCfg.Host == "" {
		return
	}
	guiStep := ""
	for _, s := range steps {
		if s == "gui" || s == "gui-if-touched" {
			guiStep = s
			break
		}
	}
	if guiStep == "" {
		return
	}

	var narrow bool
	var guiPlan GUIPlan
	if guiStep == "gui-if-touched" {
		var err error
		guiPlan, err = EvalGUI(
			ctx.hasBase,
			ctx.changed,
			r.localOS(),
			r.Config.Fields("AMBI_TEST_GUI_PATHS"),
			map[string][]string{
				"darwin":  r.Config.Fields("AMBI_TEST_GUI_PATHS_DARWIN"),
				"linux":   r.Config.Fields("AMBI_TEST_GUI_PATHS_LINUX"),
				"windows": r.Config.Fields("AMBI_TEST_GUI_PATHS_WINDOWS"),
			},
		)
		if err != nil {
			return
		}
		if !guiPlan.RunLocal && len(guiPlan.ManualOSes) == 0 {
			return
		}
		needLinux := (guiPlan.RunLocal && r.localOS() == "linux") || slices.Contains(guiPlan.ManualOSes, "linux")
		if !needLinux {
			return
		}
		narrow = true
	}

	plan := r.resolveLinuxGUIPlan(ctx.workDir, ctx.hasBase, ctx.changed, narrow, guiPlan)
	if !plan.enabled || !plan.useRemote {
		return
	}

	task, err := r.newRemoteTask(newSessionID(), ctx.workDir, r.RepoDir, r.Config.Get("AMBI_TEST_REV"), ctx.logDir, stepTimeout, plan.groups, true)
	if err != nil {
		return
	}
	task.start(rootCtx, ctx.cleanups)
	ctx.remote = task
}

func (r *Runner) newRemoteTask(session, workDir, repoDir, revSpec, logDir string, stepTimeout time.Duration, groups []string, needsPrepLock bool) (*remoteTask, error) {
	cfg := resolveRemoteLinuxConfig(r.Config)
	hooks := r.remoteHooksOrDefault()
	lockWait := 10 * time.Minute
	if lw, err := resolveRunnerLockWait(r.Config); err == nil {
		lockWait = lw
	}
	ctlPath, ctlDir, err := resolveSSHControlPath(r.StateDir, session, cfg.Host)
	if err != nil {
		return nil, err
	}
	wtKey := calcWorktreeKey(workDir, repoDir, revSpec)
	return &remoteTask{
		runner:        r,
		hooks:         hooks,
		cfg:           cfg,
		session:       session,
		workDir:       workDir,
		logDir:        logDir,
		stepTimeout:   stepTimeout,
		lockWait:      lockWait,
		needsPrepLock: needsPrepLock,
		groups:        slices.Clone(groups),
		worktreeKey:   wtKey,
		unit:          fmt.Sprintf("ambi-test-%s-linux-gui-amd64.service", session),
		controlPath:   ctlPath,
		controlDir:    ctlDir,
		phase:         remotePhasePending,
		sweepState:    remoteSweepUnrun,
		doneCh:        make(chan struct{}),
	}, nil
}

func calcWorktreeKey(workDir, repoDir, revSpec string) string {
	target := workDir
	if revSpec != "" && repoDir != "" {
		target = repoDir + "#rev"
	}
	if abs, err := filepath.Abs(target); err == nil {
		target = abs
	}
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:8])
}

func isSafeControlPath(p string) bool {
	if p == "" || len(p) > maxSSHControlPathBytes {
		return false
	}
	if strings.ContainsAny(p, " \t\r\n%'\"") {
		return false
	}
	return true
}

func resolveSSHControlPath(stateDir, session, alias string) (ctlPath string, tempDir string, err error) {
	sum := sha256.Sum256([]byte(session + "\x00" + alias))
	fileName := hex.EncodeToString(sum[:6]) + ".ctl"
	subDirName := fmt.Sprintf("ambi-ssh-%d", os.Getuid())
	candidates := []string{
		filepath.Join(os.TempDir(), subDirName),
		filepath.Join("/tmp", subDirName),
	}
	if stateDir != "" {
		candidates = append([]string{filepath.Join(stateDir, "ssh")}, candidates...)
	}
	for _, dir := range candidates {
		cand := filepath.Join(dir, fileName)
		if isSafeControlPath(cand) && os.MkdirAll(dir, 0o700) == nil {
			return cand, "", nil
		}
	}

	dir, err := os.MkdirTemp("/tmp", "ambic-")
	if err != nil {
		if dir, err = os.MkdirTemp("", "ambic-"); err != nil {
			return "", "", err
		}
	}
	_ = os.Chmod(dir, 0o700)
	cand := filepath.Join(dir, "c.ctl")
	if !isSafeControlPath(cand) {
		_ = os.RemoveAll(dir)
		return "", "", errors.New("failed to construct safe SSH ControlPath within byte/character limits")
	}
	return cand, dir, nil
}

func (t *remoteTask) start(parentCtx context.Context, cleanups *cleanupStack) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	t.ctx, t.cancel = context.WithCancel(parentCtx)
	t.mu.Lock()
	t.phase = remotePhaseRunning
	t.mu.Unlock()

	t.unregCleanup = cleanups.push(func() {
		t.stopAndWait()
	})
	go t.run()
}

func (t *remoteTask) stopAndWait() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.phase == remotePhasePending {
		t.phase = remotePhaseCancelled
		t.mu.Unlock()
		close(t.doneCh)
		return
	}
	cancel := t.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	<-t.doneCh
}

func (t *remoteTask) wait() remoteOutcome {
	return t.waitContext(context.Background())
}

func (t *remoteTask) waitContext(waitCtx context.Context) remoteOutcome {
	if t == nil {
		return remoteOutcome{class: remoteOutcomeInfraFail, rc: 1, note: "remote task is nil"}
	}
	if waitCtx == nil {
		waitCtx = context.Background()
	}
	select {
	case <-t.doneCh:
	case <-waitCtx.Done():
		t.stopAndWait()
		if t.unregCleanup != nil {
			t.unregCleanup()
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.phase == remotePhaseDone && t.outcome.class != remoteOutcomeCancelled && t.outcome.class != "" {
			return t.outcome
		}
		return remoteOutcome{
			class: remoteOutcomeCancelled,
			rc:    1,
			note:  "remote linux run cancelled by step context",
		}
	}
	if t.unregCleanup != nil {
		t.unregCleanup()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.outcome
}

func (t *remoteTask) snapshotInfo() (treeHash, snapshotCommit, leftovers, fallback string, prepared bool, class remoteOutcomeClass, fallbackUsed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.treeHash, t.snapshotCommit, t.sweepLeftovers, t.cfg.Fallback, t.prepared, t.outcome.class, t.outcome.fallbackUsed
}

func (t *remoteTask) sweepStatusInfo() (state remoteSweepState, leftovers string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sweepState == "" {
		return remoteSweepUnrun, t.sweepLeftovers
	}
	return t.sweepState, t.sweepLeftovers
}

func (t *remoteTask) setFallbackNote(reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.outcome.fallbackNote = sanitizeRemoteError(reason)
}

func (t *remoteTask) markFallbackUsed(reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.outcome.fallbackUsed = true
	t.outcome.fallbackNote = sanitizeRemoteError(reason)
}

func (t *remoteTask) run() {
	defer close(t.doneCh)
	defer t.cleanupSSH()

	outcome := t.executeLifecycle()
	hasTerminal := outcome.class == remoteOutcomePass ||
		outcome.class == remoteOutcomeTestFail ||
		outcome.class == remoteOutcomeAttention ||
		outcome.class == remoteOutcomeTimeout ||
		outcome.class == remoteOutcomeOOM
	if t.ctx.Err() != nil && !hasTerminal {
		t.cleanupRemoteUnit()
		outcome = remoteOutcome{
			class: remoteOutcomeCancelled,
			rc:    1,
			note:  "remote linux run cancelled",
		}
	}

	t.mu.Lock()
	t.outcome = outcome
	if t.ctx.Err() != nil && outcome.class == remoteOutcomeCancelled {
		t.phase = remotePhaseCancelled
	} else {
		t.phase = remotePhaseDone
	}
	t.mu.Unlock()
}

func (t *remoteTask) executeLifecycle() remoteOutcome {
	// 1. Pre-run sweep on the remote host (must run before resource probe so
	// reclaimed containers/units/images free disk and memory first).
	sweepRes, err := t.runPreSweep()
	if err != nil {
		if t.ctx.Err() != nil {
			return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
		}
		t.mu.Lock()
		t.sweepState = remoteSweepFailed
		t.mu.Unlock()
		return remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("pre-run sweep failed on %s: %v", t.cfg.Host, err)),
		}
	}
	t.mu.Lock()
	switch {
	case sweepRes.hasLeftovers:
		t.sweepState = remoteSweepLeftovers
		t.sweepLeftovers = sweepRes.summary
	case sweepRes.skippedBusy:
		t.sweepState = remoteSweepSkippedBusy
	default:
		t.sweepState = remoteSweepClean
	}
	t.mu.Unlock()

	// 2. Remote capability & resource probe (SSH, Docker, RAM+swap, >= 10 GiB disk, systemd).
	if err := t.probeRemoteHost(); err != nil {
		if t.ctx.Err() != nil {
			return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
		}
		return remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("remote probe failed on %s: %v", t.cfg.Host, err)),
		}
	}

	var wpeImage string
	if t.runner != nil {
		wpeImage = strings.TrimSpace(configGetenv(t.runner.Config)("AMBI_LINUX_WPE_IMAGE"))
		if err := validateLinuxContainerImage(wpeImage); err != nil {
			return remoteOutcome{
				class: remoteOutcomeInfraFail,
				rc:    2,
				note:  sanitizeRemoteError(err.Error()),
			}
		}
	}

	commitHash, neededImages, runtimeBudget, failOutcome := t.prepareLocalPayload()
	if failOutcome != nil {
		return *failOutcome
	}

	// 6. Run optional non-unattended prepare + test groups atomically in one systemd unit under run.lock.
	return t.runRemoteTransientUnit(commitHash, neededImages, wpeImage, runtimeBudget)
}

// prepareLocalPayload runs local stages 3-5 (git snapshot/push, native deps
// sync, Dockerfile digest computation). Pre-started tasks hold a cancellable
// shared LOCK_SH strictly across these stages so they do not contend with a
// local exclusive step.
func (t *remoteTask) prepareLocalPayload() (commitHash string, neededImages []string, runtimeBudget time.Duration, failOutcome *remoteOutcome) {
	if t.needsPrepLock && t.runner != nil {
		prepWait, err := resolveRunnerLockWait(t.runner.Config)
		if err != nil {
			out := remoteOutcome{
				class: remoteOutcomeInfraFail,
				rc:    2,
				note:  sanitizeRemoteError(fmt.Sprintf("resolve prep lock wait: %v", err)),
			}
			return "", nil, 0, &out
		}
		lockPath := ResolveExclusiveLockPath(t.runner.Config)
		prepLock, err := acquireLockContextWith(t.ctx, lockPath, false, LockMeta{}, prepWait, t.runner.lockPollInterval, nil, t.runner.Now, sleepContext)
		if err != nil {
			if t.ctx.Err() != nil {
				out := remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
				return "", nil, 0, &out
			}
			if errors.Is(err, ErrLockBusy) {
				out := remoteOutcome{
					class: remoteOutcomePrepLockSkipped,
					rc:    1,
					note:  sanitizeRemoteError(fmt.Sprintf("prestart skipped due to busy lock: %v", err)),
				}
				return "", nil, 0, &out
			}
			out := remoteOutcome{
				class: remoteOutcomeInfraFail,
				rc:    2,
				note:  sanitizeRemoteError(fmt.Sprintf("acquire prestart shared lock: %v", err)),
			}
			return "", nil, 0, &out
		}
		defer prepLock.Release()
	}

	// 3. Create temporary-index git snapshot and push to bare repo under unique ref.
	// Worktree checkout + clean runs inside the systemd transient unit once run.lock is acquired.
	treeHash, snapCommit, err := createGitSnapshot(t.ctx, t.workDir, t.session)
	if err != nil {
		if t.ctx.Err() != nil {
			out := remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			return "", nil, 0, &out
		}
		out := remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("create git snapshot failed: %v", err)),
		}
		return "", nil, 0, &out
	}
	t.mu.Lock()
	t.treeHash = treeHash
	t.snapshotCommit = snapCommit
	t.mu.Unlock()

	pushCtx, cancelPush := context.WithTimeout(t.ctx, 5*time.Minute)
	pushErr := pushGitSnapshot(pushCtx, t.workDir, t.hooks.sshBin, t.controlPath, t.cfg.Host, t.cfg.Root, t.worktreeKey, treeHash, snapCommit)
	cancelPush()
	if pushErr != nil {
		if t.ctx.Err() != nil {
			out := remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			return "", nil, 0, &out
		}
		out := remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("git snapshot sync to %s failed: %v", t.cfg.Host, pushErr)),
		}
		return "", nil, 0, &out
	}

	// 4. Sync remote native dependencies offline cache against snapshot commit before prepare/run.
	if err := t.syncRemoteNativeDepsCache(snapCommit); err != nil {
		if t.ctx.Err() != nil {
			out := remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			return "", nil, 0, &out
		}
		out := remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("sync remote native deps cache on %s failed: %v", t.cfg.Host, err)),
		}
		return "", nil, 0, &out
	}

	// 5. Compute required images and reserve on-demand prepare budget (capped by stepTimeout);
	// authoritative docker image inspect + prepare + tests execute inside run.lock.
	neededImages, err = computeLinuxDockerfileDigests(t.ctx, t.workDir, snapCommit, t.groups)
	if err != nil {
		out := remoteOutcome{
			class: remoteOutcomeInfraFail,
			rc:    2,
			note:  sanitizeRemoteError(fmt.Sprintf("compute Dockerfile digest: %v", err)),
		}
		return "", nil, 0, &out
	}
	runtimeBudget = calcRemoteRuntimeMaxSec(t.groups, t.stepTimeout)
	if len(neededImages) > 0 {
		runtimeBudget += defaultRemotePrepareTimeout
		if t.stepTimeout > 0 {
			runtimeBudget = min(runtimeBudget, t.stepTimeout)
		}
	}
	return snapCommit, neededImages, runtimeBudget, nil
}

type remoteSweepResult struct {
	hasLeftovers bool
	skippedBusy  bool
	summary      string
}

var sweepSummaryRe = regexp.MustCompile(`sweep:\s+summary\s+stale_units=(\d+)\s+orphan_containers=(\d+)`)

func (t *remoteTask) runPreSweep() (remoteSweepResult, error) {
	ctx, cancel := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	defer cancel()
	script := fmt.Sprintf(`set -u
root=%s
sweep="$root/bin/ambi-ci-sweep.sh"
if [ ! -x "$sweep" ]; then
  echo "AMBI_SWEEP_MISSING: $sweep" >&2
  exit 127
fi
"$sweep" --root "$root"
`, shellQuote(t.cfg.Root))
	stdout, stderr, rc, err := t.runSSH(ctx, script, "bash -s")
	combined := strings.TrimSpace(string(stdout) + "\n" + string(stderr))
	if err != nil || rc != 0 {
		if combined == "" && err != nil {
			return remoteSweepResult{}, err
		}
		return remoteSweepResult{}, fmt.Errorf("exit %d: %s", rc, combined)
	}
	return parseSweepOutput(combined), nil
}

func parseSweepOutput(out string) remoteSweepResult {
	skippedBusy := strings.Contains(out, "run.lock busy") || strings.Contains(out, "another sweep holds")
	var staleUnits, orphanContainers int
	if m := sweepSummaryRe.FindStringSubmatch(out); len(m) == 3 {
		staleUnits, _ = strconv.Atoi(m[1])
		orphanContainers, _ = strconv.Atoi(m[2])
	}
	hasHeartbeat := strings.Contains(out, "removed stale heartbeat")
	hasStopped := strings.Contains(out, "stopped stale unit")
	hasRemovedContainer := strings.Contains(out, "removed orphan container")
	if staleUnits > 0 || orphanContainers > 0 || hasHeartbeat || hasStopped || hasRemovedContainer {
		var details []string
		for line := range strings.Lines(out) {
			line = strings.TrimSpace(line)
			if strings.Contains(line, "stopped stale unit") ||
				strings.Contains(line, "removed orphan container") ||
				strings.Contains(line, "removed stale heartbeat") ||
				strings.Contains(line, "sweep: summary") {
				details = append(details, line)
			}
		}
		if skippedBusy {
			details = append(details, "skipped-busy")
		}
		return remoteSweepResult{
			hasLeftovers: true,
			skippedBusy:  skippedBusy,
			summary:      fmt.Sprintf("stale_units=%d orphan_containers=%d (%s)", staleUnits, orphanContainers, strings.Join(details, "; ")),
		}
	}
	return remoteSweepResult{skippedBusy: skippedBusy}
}

func (t *remoteTask) probeRemoteHost() error {
	ctx, cancel := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	defer cancel()
	script := fmt.Sprintf(`set -u
root=%s
for bin in docker git flock systemd-run systemctl gzip; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "PROBE_FAIL: missing $bin on remote host" >&2
    exit 1
  fi
done
if [ ! -f "$root/repo.git/HEAD" ]; then
  echo "PROBE_FAIL: bare repo missing at $root/repo.git" >&2
  exit 1
fi
if ! docker_mem=$(docker info --format '{{.MemTotal}}' 2>/dev/null); then
  echo "PROBE_FAIL: docker daemon unavailable" >&2
  exit 1
fi
if ! docker ps -q >/dev/null 2>&1; then
  echo "PROBE_FAIL: docker ps failed" >&2
  exit 1
fi
avail_mib=$(df -Pm "$root" 2>/dev/null | awk 'NR == 2 { print $4 }')
case "$avail_mib" in
  ''|*[!0-9]*)
    echo "PROBE_FAIL: cannot read available disk on $root" >&2
    exit 1
    ;;
esac
if [ "$avail_mib" -lt %d ]; then
  echo "PROBE_FAIL: low disk space ${avail_mib} MiB (< %d MiB)" >&2
  exit 1
fi
meminfo_file=${AMBI_PROC_MEMINFO:-/proc/meminfo}
mem_line=$(awk '
  $1 == "MemTotal:" { total = int($2 / 1024) }
  $1 == "SwapTotal:" { swap = int($2 / 1024) }
  $1 == "MemAvailable:" { avail = int($2 / 1024); has_avail = 1 }
  $1 == "SwapFree:" { swap_free = int($2 / 1024) }
  END {
    if (total == "") exit 1
    if (swap == "") swap = 0
    if (has_avail == "") has_avail = 0
    if (avail == "") avail = 0
    if (swap_free == "") swap_free = 0
    printf "%%d %%d %%d %%d %%d\n", total, swap, has_avail, avail, swap_free
  }
' "$meminfo_file" 2>/dev/null) || {
  echo "PROBE_FAIL: cannot read /proc/meminfo" >&2
  exit 1
}
set -- $mem_line
phys_mib=$1
swap_mib=$2
has_avail=$3
avail_mem_mib=$4
swap_free_mib=$5
if [ "$phys_mib" -lt %d ]; then
  echo "PROBE_FAIL: physical RAM ${phys_mib} MiB (< %d MiB)" >&2
  exit 1
fi
if [ $((phys_mib + swap_mib)) -lt %d ]; then
  echo "PROBE_FAIL: RAM+swap $((phys_mib + swap_mib)) MiB (< %d MiB)" >&2
  exit 1
fi
if [ "$has_avail" -eq 1 ] && [ $((avail_mem_mib + swap_free_mib)) -lt %d ]; then
  echo "PROBE_FAIL: available RAM+swap $((avail_mem_mib + swap_free_mib)) MiB (< %d MiB)" >&2
  exit 1
fi
if [ "$(id -u)" -ne 0 ]; then
  export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
  export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"
  if ! systemctl --user list-units --all --no-legend >/dev/null 2>&1; then
    echo "PROBE_FAIL: user systemd bus unavailable" >&2
    exit 1
  fi
fi
echo "PROBE_OK disk_mib=${avail_mib} phys_mib=${phys_mib} swap_mib=${swap_mib}"
`, shellQuote(t.cfg.Root),
		remoteMinDiskMiB, remoteMinDiskMiB,
		remoteMinPhysMemMiB, remoteMinPhysMemMiB,
		remoteMinMemPlusSwapMiB, remoteMinMemPlusSwapMiB,
		remoteMinPhysMemMiB, remoteMinPhysMemMiB)
	stdout, stderr, rc, err := t.runSSH(ctx, script, "bash -s")
	if err != nil || rc != 0 {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(stdout))
		}
		if msg == "" && err != nil {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	if !strings.Contains(string(stdout), "PROBE_OK") {
		return fmt.Errorf("unexpected probe output: %s", strings.TrimSpace(string(stdout)))
	}
	return nil
}

type nativeDepCacheItem struct {
	relPath string
	sha256  string
	absPath string
}

func (t *remoteTask) syncRemoteNativeDepsCache(commitHash string) error {
	if t.hooks.syncDepsFn != nil {
		return t.hooks.syncDepsFn(t.ctx, t)
	}
	if t.hooks.listNativeDepsFn == nil && t.hooks.downloadNativeDepsFn == nil {
		if _, err := readRepoFileAtCommit(t.ctx, t.workDir, commitHash, "cmd/ambi-dependencies/main.go"); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
	}

	toolDir := t.workDir
	if t.hooks.listNativeDepsFn == nil && t.hooks.downloadNativeDepsFn == nil && commitHash != "" {
		if _, err := readRepoFileAtCommit(t.ctx, t.workDir, commitHash, "go.mod"); err == nil {
			snapToolDir, exErr := extractSnapshotDepsToolDir(t.ctx, t.workDir, commitHash)
			if exErr != nil {
				return exErr
			}
			defer os.RemoveAll(snapToolDir)
			toolDir = snapToolDir
		}
	}

	snapManifest, _ := readRepoFileAtCommit(t.ctx, t.workDir, commitHash, "internal/nativedeps/manifest.go")

	items, exactFastPath, err := t.resolveRemoteNativeDepItems(toolDir, snapManifest)
	if err != nil {
		return err
	}

	matched := map[string]bool{}
	if exactFastPath && len(items) > 0 {
		if m, checkErr := t.checkRemoteNativeDepsCache(items); checkErr == nil {
			matched = m
			allHit := true
			for _, it := range items {
				if !matched[it.relPath] {
					allHit = false
					break
				}
			}
			if allHit {
				return nil
			}
		}
	}

	dlDir, err := os.MkdirTemp("", "ambi-remote-deps-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dlDir)

	if err := t.downloadLocalNativeDeps(toolDir, dlDir); err != nil {
		return err
	}

	localItems, err := collectDownloadedNativeDeps(dlDir)
	if err != nil {
		return err
	}
	if len(localItems) == 0 {
		return errors.New("ambi-dependencies download produced no files for linux-amd64")
	}

	if !exactFastPath || len(matched) == 0 {
		if m, checkErr := t.checkRemoteNativeDepsCache(localItems); checkErr == nil {
			matched = m
		}
	}

	for _, it := range localItems {
		if matched[it.relPath] {
			continue
		}
		if err := t.uploadFileChunked(it.absPath, it.relPath, it.sha256); err != nil {
			return err
		}
	}
	return nil
}

func extractSnapshotDepsToolDir(ctx context.Context, workDir, commitHash string) (string, error) {
	tarBytes, err := runGitBytesWithEnv(ctx, workDir, nil, "archive", "--format=tar", commitHash, "--",
		"go.mod", "go.sum", "cmd/ambi-dependencies", "internal/nativedeps")
	if err != nil {
		return "", fmt.Errorf("git archive snapshot deps tools: %w", err)
	}
	dir, err := os.MkdirTemp("", "ambi-snap-deps-*")
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "tar", "-xf", "-", "-C", dir)
	cmd.Stdin = bytes.NewReader(tarBytes)
	cmd.WaitDelay = 5 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("extract snapshot deps tools: %w (%s)", err, sanitizeRemoteError(string(out)))
	}
	return dir, nil
}

func (t *remoteTask) resolveRemoteNativeDepItems(toolDir string, snapManifest []byte) ([]nativeDepCacheItem, bool, error) {
	if !bytes.Equal(snapManifest, nativedeps.ManifestSource) {
		return nil, false, nil
	}
	entries, err := t.listNativeDeps(toolDir)
	if err != nil || len(entries) == 0 {
		return nil, false, err
	}
	var items []nativeDepCacheItem
	seen := make(map[string]bool)
	for _, entry := range entries {
		pkg, ok := nativedeps.Lookup(entry.Component, "linux/amd64")
		if !ok || pkg.Version != entry.Version || pkg.Archive.URL != entry.ArchiveURL || !strings.EqualFold(pkg.Archive.SHA256, entry.ArchiveSHA256) {
			return nil, false, nil
		}
		sources := []struct{ url, sha string }{{pkg.Archive.URL, pkg.Archive.SHA256}}
		for _, f := range pkg.Files {
			if f.DownloadURL != "" {
				sources = append(sources, struct{ url, sha string }{f.DownloadURL, f.SHA256})
			}
		}
		for _, s := range sources {
			name := path.Base(strings.SplitN(s.url, "?", 2)[0])
			rel := path.Join(pkg.Component, pkg.Version, name)
			if err := validateSafeCacheRelPath(rel); err != nil {
				return nil, false, err
			}
			if !seen[rel] {
				seen[rel] = true
				items = append(items, nativeDepCacheItem{relPath: rel, sha256: strings.ToLower(s.sha)})
			}
		}
	}
	return items, len(items) > 0, nil
}

func (t *remoteTask) listNativeDeps(toolDir string) ([]nativeDepListEntry, error) {
	if t.hooks.listNativeDepsFn != nil {
		return t.hooks.listNativeDepsFn(t.ctx, toolDir)
	}
	ctx, cancel := context.WithTimeout(t.ctx, max(t.hooks.actionTimeout, 2*time.Minute))
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "./cmd/ambi-dependencies", "list", "-target", "linux-amd64", "-components", "wgpu,accesskit", "-json")
	cmd.Dir = toolDir
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("list linux-amd64 native deps: %w (%s)", err, sanitizeRemoteError(string(out)))
	}
	var entries []nativeDepListEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, fmt.Errorf("parse ambi-dependencies list json: %w", err)
	}
	return entries, nil
}

func (t *remoteTask) downloadLocalNativeDeps(toolDir, outDir string) error {
	if t.hooks.downloadNativeDepsFn != nil {
		return t.hooks.downloadNativeDepsFn(t.ctx, toolDir, outDir)
	}
	ctx, cancel := context.WithTimeout(t.ctx, defaultRemotePrepareTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "run", "./cmd/ambi-dependencies", "download", "-target", "linux-amd64", "-components", "wgpu,accesskit", "-o", outDir)
	cmd.Dir = toolDir
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("download linux-amd64 native deps: %w (%s)", err, sanitizeRemoteError(string(out)))
	}
	return nil
}

func collectDownloadedNativeDeps(dlDir string) ([]nativeDepCacheItem, error) {
	var items []nativeDepCacheItem
	err := filepath.WalkDir(dlDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dlDir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if err := validateSafeCacheRelPath(relSlash); err != nil {
			return err
		}
		sum, err := nativedeps.SHA256File(p)
		if err != nil {
			return err
		}
		items = append(items, nativeDepCacheItem{
			relPath: relSlash,
			sha256:  strings.ToLower(sum),
			absPath: p,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b nativeDepCacheItem) int {
		return strings.Compare(a.relPath, b.relPath)
	})
	return items, nil
}

func validateSafeCacheRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return fmt.Errorf("unsafe deps cache path %q", rel)
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("unsafe deps cache path segment %q", rel)
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '+'
			if !ok {
				return fmt.Errorf("disallowed character in deps cache path %q", rel)
			}
		}
	}
	return nil
}

func (t *remoteTask) checkRemoteNativeDepsCache(items []nativeDepCacheItem) (map[string]bool, error) {
	if len(items) == 0 {
		return map[string]bool{}, nil
	}
	ctx, cancel := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	defer cancel()

	var b strings.Builder
	b.WriteString("set -u\n")
	b.WriteString("cache_root=" + shellQuote(t.cfg.Root+"/deps-cache") + "\n")
	b.WriteString(`file_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" 2>/dev/null | awk '{print $1}' | tr 'A-F' 'a-f'
  else
    shasum -a 256 "$1" 2>/dev/null | awk '{print $1}' | tr 'A-F' 'a-f'
  fi
}
`)
	for _, it := range items {
		qRel := shellQuote(it.relPath)
		qSHA := shellQuote(strings.ToLower(it.sha256))
		fmt.Fprintf(&b, `f="$cache_root/"%s
if [ -f "$f" ] && [ "$(file_sha256 "$f")" = %s ]; then
  printf 'HIT:%%s\n' %s
else
  printf 'MISS:%%s\n' %s
fi
`, qRel, qSHA, qRel, qRel)
	}
	stdout, stderr, rc, err := t.runSSH(ctx, b.String(), "bash -s")
	if err != nil || rc != 0 {
		return nil, fmt.Errorf("check remote deps-cache exit %d: %s", rc, sanitizeRemoteError(string(stderr)))
	}
	matched := make(map[string]bool, len(items))
	for line := range strings.Lines(string(stdout)) {
		line = strings.TrimSpace(line)
		if rel, ok := strings.CutPrefix(line, "HIT:"); ok {
			matched[rel] = true
		}
	}
	return matched, nil
}

func (t *remoteTask) uploadFileChunked(localAbsPath, relPath, wantSHA string) error {
	f, err := os.Open(localAbsPath)
	if err != nil {
		return err
	}
	defer f.Close()

	chunkSize := t.hooks.depsChunkBytes
	if chunkSize <= 0 {
		chunkSize = defaultRemoteDepsChunkBytes
	}

	finalPath := path.Join(t.cfg.Root, "deps-cache", relPath)
	finalDir := path.Dir(finalPath)
	incomingSessionDir := path.Join(t.cfg.Root, "deps-cache", ".incoming", t.session)
	partPath := path.Join(incomingSessionDir, relPath+".part")
	partSubDir := path.Dir(partPath)
	chkPath := partPath + ".chk"

	prepCtx, cancelPrep := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	prepScript := fmt.Sprintf("set -eu\nmkdir -p %s %s\n: > %s\n", shellQuote(finalDir), shellQuote(partSubDir), shellQuote(partPath))
	_, prepErrOut, prepRC, prepErr := t.runSSH(prepCtx, prepScript, "bash -s")
	cancelPrep()
	if prepErr != nil || prepRC != 0 {
		return fmt.Errorf("prepare remote deps staging %s exit %d: %s", relPath, prepRC, sanitizeRemoteError(string(prepErrOut)))
	}

	cleanupPart := func() {
		rmCtx, cancelRm := context.WithTimeout(context.Background(), t.hooks.stopTimeout)
		defer cancelRm()
		_, _, _, _ = t.runSSH(rmCtx, fmt.Sprintf("rm -f %s %s\n", shellQuote(chkPath), shellQuote(partPath)), "bash -s")
	}

	buf := make([]byte, chunkSize)
	for {
		n, readErr := io.ReadFull(f, buf)
		if n > 0 {
			chunkCtx, cancelChunk := context.WithTimeout(t.ctx, max(t.hooks.actionTimeout, 2*time.Minute))
			chunkCmd := fmt.Sprintf("cat > %s && got=$(wc -c < %s | tr -d '[:space:]') && { [ \"$got\" = \"%d\" ] || { rm -f %s; echo \"CHUNK_LEN_MISMATCH:$got!=%d\" >&2; exit 1; }; } && cat %s >> %s && rm -f %s",
				shellQuote(chkPath), shellQuote(chkPath), n, shellQuote(chkPath), n, shellQuote(chkPath), shellQuote(partPath), shellQuote(chkPath))
			_, chunkErrOut, chunkRC, chunkErr := t.runSSHBytes(chunkCtx, buf[:n], chunkCmd)
			cancelChunk()
			if chunkErr != nil || chunkRC != 0 {
				cleanupPart()
				return fmt.Errorf("upload chunk for %s exit %d: %s", relPath, chunkRC, sanitizeRemoteError(string(chunkErrOut)))
			}
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			cleanupPart()
			return readErr
		}
	}

	finCtx, cancelFin := context.WithTimeout(t.ctx, max(t.hooks.actionTimeout, time.Minute))
	finScript := fmt.Sprintf(`set -eu
part=%s
final=%s
want=%s
inc_dir=%s
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$part" | awk '{print $1}' | tr 'A-F' 'a-f')
else
  got=$(shasum -a 256 "$part" | awk '{print $1}' | tr 'A-F' 'a-f')
fi
if [ "$got" != "$want" ]; then
  rm -f "$part"
  echo "REMOTE_DEPS_SHA256_MISMATCH:$got" >&2
  exit 1
fi
chmod 0644 "$part"
mv -f "$part" "$final"
rmdir -p "$inc_dir" 2>/dev/null || true
`, shellQuote(partPath), shellQuote(finalPath), shellQuote(strings.ToLower(wantSHA)), shellQuote(incomingSessionDir))
	_, finErrOut, finRC, finErr := t.runSSH(finCtx, finScript, "bash -s")
	cancelFin()
	if finErr != nil || finRC != 0 {
		cleanupPart()
		return fmt.Errorf("finalize remote dep %s exit %d: %s", relPath, finRC, sanitizeRemoteError(string(finErrOut)))
	}
	return nil
}

func remoteSnapshotRef(worktreeKey, treeHash string) string {
	shortTree := treeHash
	if len(shortTree) > 8 {
		shortTree = shortTree[:8]
	}
	if shortTree != "" {
		return fmt.Sprintf("refs/ambi-test/%s-%s", worktreeKey, shortTree)
	}
	return fmt.Sprintf("refs/ambi-test/%s", worktreeKey)
}

var gitSnapshotLocks sync.Map

func lockGitSnapshotRepo(workDir string) func() {
	key := workDir
	if out, err := runGitWithEnv(context.Background(), workDir, nil, "rev-parse", "--git-common-dir"); err == nil && out != "" {
		if !filepath.IsAbs(out) {
			out = filepath.Join(workDir, out)
		}
		key = filepath.Clean(out)
	} else if abs, err := filepath.Abs(workDir); err == nil {
		key = abs
	}
	val, _ := gitSnapshotLocks.LoadOrStore(key, &sync.Mutex{})
	mu := val.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func createGitSnapshot(ctx context.Context, workDir, session string) (treeHash, commitHash string, err error) {
	unlock := lockGitSnapshotRepo(workDir)
	defer unlock()

	if _, err := runGitWithEnv(ctx, workDir, nil, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", "", fmt.Errorf("verify HEAD: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "ambi-idx-*")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmpDir)
	idxPath := filepath.Join(tmpDir, "index")
	gitEnv := filteredGitEnv(os.Environ(), idxPath)

	if _, err := runGitWithEnv(ctx, workDir, gitEnv, "read-tree", "HEAD"); err != nil {
		return "", "", fmt.Errorf("git read-tree HEAD: %w", err)
	}
	if _, err := runGitWithEnv(ctx, workDir, gitEnv, "add", "-A"); err != nil {
		return "", "", fmt.Errorf("git add -A: %w", err)
	}
	treeHash, err = runGitWithEnv(ctx, workDir, gitEnv, "write-tree")
	if err != nil {
		return "", "", fmt.Errorf("git write-tree: %w", err)
	}
	commitHash, err = runGitWithEnv(ctx, workDir, gitEnv, "commit-tree", treeHash, "-p", "HEAD", "-m", "ambi-test snapshot "+session)
	if err != nil {
		return "", "", fmt.Errorf("git commit-tree: %w", err)
	}
	return treeHash, commitHash, nil
}

func pushGitSnapshot(ctx context.Context, workDir, sshBin, controlPath, alias, root, worktreeKey, treeHash, commitHash string) error {
	sshParts := []string{shellQuote(sshBin)}
	for _, a := range sshBaseArgs(controlPath) {
		sshParts = append(sshParts, shellQuote(a))
	}
	gitSSHCmd := strings.Join(sshParts, " ")
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GIT_SSH" || k == "GIT_SSH_COMMAND" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_SSH_COMMAND="+gitSSHCmd)

	remoteRepo := fmt.Sprintf("%s:%s/repo.git", alias, root)
	refName := remoteSnapshotRef(worktreeKey, treeHash)
	refSpec := fmt.Sprintf("+%s:%s", commitHash, refName)
	out, err := runGitWithEnv(ctx, workDir, env, "push", "-q", remoteRepo, refSpec)
	if err != nil {
		return fmt.Errorf("git push %s %s: %w (%s)", sanitizeRemoteError(remoteRepo), refSpec, err, sanitizeRemoteError(out))
	}
	return nil
}

func filteredGitEnv(base []string, indexPath string) []string {
	env := make([]string, 0, len(base)+5)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_INDEX_FILE", "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_INDEX_FILE="+indexPath,
		"GIT_AUTHOR_NAME=ambi-test",
		"GIT_AUTHOR_EMAIL=ambi-test@local",
		"GIT_COMMITTER_NAME=ambi-test",
		"GIT_COMMITTER_EMAIL=ambi-test@local",
	)
}

func runGitBytesWithEnv(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	if env != nil {
		cmd.Env = env
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		if errBuf.Len() > 0 {
			return errBuf.Bytes(), err
		}
		return outBuf.Bytes(), err
	}
	return outBuf.Bytes(), nil
}

func runGitWithEnv(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.WaitDelay = 5 * time.Second
	if env != nil {
		cmd.Env = env
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return strings.TrimSpace(string(out)), err
	}
	return strings.TrimSpace(string(out)), nil
}

func (t *remoteTask) runRemoteTransientUnit(snapshotCommit string, neededImages []string, wpeImage string, runtimeBudget time.Duration) remoteOutcome {
	unitName := t.unit
	runsDir := fmt.Sprintf("%s/runs/%s", t.cfg.Root, t.session)
	remoteLogFile := runsDir + "/linux-gui.log"

	// Mark unit active before invoking systemd-run so async cancellation during handshake still stops it.
	t.mu.Lock()
	t.activeUnit = unitName
	t.mu.Unlock()
	deadline := t.runner.now().Add(runtimeBudget + t.hooks.reconnectGrace)
	defer func() {
		t.mu.Lock()
		if t.activeUnit == unitName {
			t.activeUnit = ""
		}
		t.mu.Unlock()
	}()

	ambiguousStart, err := t.startRemoteUnit(unitName, runsDir, remoteLogFile, snapshotCommit, neededImages, wpeImage, runtimeBudget)
	if err != nil {
		if t.ctx.Err() != nil {
			t.stopSpecificRemoteUnit(unitName)
			return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
		}
		return remoteOutcome{class: remoteOutcomeInfraFail, rc: 2, note: sanitizeRemoteError(fmt.Sprintf("start remote unit %s failed: %v", unitName, err))}
	}

	var summaryLines []string
	var curOffset int64
	backoff := t.hooks.pollInterval
	notFoundRetries := 0

	for {
		if t.ctx.Err() != nil {
			t.stopSpecificRemoteUnit(unitName)
			return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
		}
		pollRes, ok := t.pollRemoteUnit(unitName, runsDir, remoteLogFile, curOffset)
		if !ok {
			closeSSHControlMaster(t.hooks.sshBin, t.cfg.Host, t.controlPath, false)
			now := t.runner.now()
			if !now.Before(deadline) {
				return remoteOutcome{
					class: remoteOutcomeInfraFail, rc: 2, summaryLines: summaryLines,
					note: sanitizeRemoteError(fmt.Sprintf("lost SSH connection to %s past RuntimeMaxSec + %s", t.cfg.Host, t.hooks.reconnectGrace)),
				}
			}
			if !sleepWithContext(t.ctx, min(backoff, deadline.Sub(now))) {
				t.stopSpecificRemoteUnit(unitName)
				return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			}
			backoff = min(backoff*2, t.hooks.reconnectMaxBackoff)
			continue
		}

		if pollRes.prepared {
			t.mu.Lock()
			t.prepared = true
			t.mu.Unlock()
		}
		if ambiguousStart {
			if pollRes.loadState == "not-found" && pollRes.serviceResult == "" && !pollRes.hasRC && !pollRes.unitStarted && !pollRes.lockAcquired && !pollRes.lockTimeout && !pollRes.oomDetected {
				if notFoundRetries < 1 {
					notFoundRetries++
					if !sleepWithContext(t.ctx, min(2*time.Second, t.hooks.pollInterval)) {
						t.stopSpecificRemoteUnit(unitName)
						return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
					}
					continue
				}
				return remoteOutcome{class: remoteOutcomeInfraFail, rc: 2, note: sanitizeRemoteError(fmt.Sprintf("remote unit %s did not start after ambiguous systemd-run response", unitName))}
			}
			ambiguousStart = false
			notFoundRetries = 0
		}

		curOffset = pollRes.newOffset
		backoff = t.hooks.pollInterval
		summaryLines = append(summaryLines, pollRes.summaryLines...)
		if isUnitRunningState(pollRes.activeState) {
			if !sleepWithContext(t.ctx, t.hooks.pollInterval) {
				t.stopSpecificRemoteUnit(unitName)
				return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			}
			continue
		}
		if pollRes.loadState == "not-found" && pollRes.serviceResult == "" && !pollRes.hasRC && !pollRes.lockTimeout && !pollRes.oomDetected && notFoundRetries < 1 {
			notFoundRetries++
			if !sleepWithContext(t.ctx, min(500*time.Millisecond, t.hooks.pollInterval)) {
				t.stopSpecificRemoteUnit(unitName)
				return remoteOutcome{class: remoteOutcomeCancelled, rc: 1}
			}
			continue
		}

		outcome := classifyRemoteUnitResult(pollRes, summaryLines)
		t.resetFailedRemoteUnit(unitName)
		if outcome.class == remoteOutcomeInfraFail {
			return outcome
		}
		fetchDeadline := deadline
		if t.hooks.reconnectGrace > 0 {
			if capDeadline := t.runner.now().Add(t.hooks.reconnectGrace); capDeadline.Before(fetchDeadline) {
				fetchDeadline = capDeadline
			}
		}
		fullBody, err := t.fetchRemoteLogWithRetry(remoteLogFile, fetchDeadline)
		if err != nil {
			outcome.logFetchErr = errors.New(sanitizeRemoteError(err.Error()))
			return outcome
		}
		outcome.fullLog = fullBody
		if savedPath, saveErr := t.saveFullLog(fullBody); saveErr != nil {
			outcome.logSaveErr = saveErr
		} else {
			outcome.logSavedPath = savedPath
		}
		return outcome
	}
}

func (t *remoteTask) startRemoteUnit(unitName, runsDir, remoteLogFile, snapshotCommit string, neededImages []string, wpeImage string, runtimeBudget time.Duration) (ambiguous bool, err error) {
	ctx, cancel := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	defer cancel()

	lockWaitSec := int64(t.lockWait.Seconds())
	if t.lockWait > 0 && lockWaitSec == 0 {
		lockWaitSec = 1
	}
	flockCmd := `flock -n 9 || { : > "$runs/lock.timeout"; exit ` + strconv.Itoa(remoteLockTimeoutExitCode) + `; }`
	if lockWaitSec > 0 {
		flockCmd = fmt.Sprintf(`flock -w %d 9 || { : > "$runs/lock.timeout"; exit %d; }`, lockWaitSec, remoteLockTimeoutExitCode)
	}
	groupArgs := []string{"--arch", "amd64"}
	for _, g := range t.groups {
		groupArgs = append(groupArgs, shellQuote(g))
	}
	imgInspectBlock := "need_prep=0\n"
	for _, img := range neededImages {
		imgInspectBlock += fmt.Sprintf("docker image inspect %s >/dev/null 2>&1 || need_prep=1\n", shellQuote(img))
	}
	wpeEnv := ""
	if wpeImage != "" {
		wpeEnv = " AMBI_LINUX_WPE_IMAGE=" + shellQuote(wpeImage)
	}
	gpuTimeoutEnv := ""
	if t.runner != nil {
		if d, ok := gpuTestTimeoutFromConfig(t.runner.Config); ok {
			gpuTimeoutEnv = " AMBI_GPU_TEST_TIMEOUT=" + shellQuote(d.String())
		}
	}
	depsCache := shellQuote(t.cfg.Root + "/deps-cache")
	qSession := shellQuote(t.session)
	qRuns := shellQuote(runsDir)

	innerScript := fmt.Sprintf(`set -u
runs=%s
: > "$runs/unit.started"
exec 9>>%s
%s
: > "$runs/lock.acquired"
root=%s
wt=%s
snap=%s
repo="$root/repo.git"
mkdir -p "$root/work" || exit 1
if [ ! -e "$wt/.git" ] || ! git -C "$wt" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  rm -rf "$wt"
  git -C "$repo" worktree prune >/dev/null 2>&1 || true
  git -C "$repo" worktree add --force --detach "$wt" "$snap" || exit 1
elif ! git -C "$wt" checkout -f --detach "$snap"; then
  rm -rf "$wt"
  git -C "$repo" worktree prune >/dev/null 2>&1 || true
  git -C "$repo" worktree add --force --detach "$wt" "$snap" || exit 1
fi
git -C "$wt" clean -fdx -e /third_party || exit 1
cd "$wt" || exit 1
%sif [ "$need_prep" -eq 1 ]; then
  prep_rc=0
  env AMBI_TEST_UNATTENDED=0 AMBI_AUTO_FETCH=0 AMBI_TEST_SESSION=%s AMBI_DEPENDENCIES_CACHE=%s%s scripts/linux/container-test.sh --arch amd64 prepare || prep_rc=$?
  if [ "$prep_rc" -ne 0 ]; then
    : > "$runs/prep.failed"
    printf '%%s\n' "$prep_rc" > "$runs/rc.tmp" && mv -f "$runs/rc.tmp" "$runs/rc"
    exit "$prep_rc"
  fi
  : > "$runs/prepared"
fi
rc=0
env AMBI_TEST_UNATTENDED=1 AMBI_AUTO_FETCH=0 AMBI_TEST_SESSION=%s AMBI_DEPENDENCIES_CACHE=%s AMBI_TEST_OOM_MARKER="$runs/oom.detected"%s%s scripts/linux/container-test.sh %s || rc=$?
printf '%%s\n' "$rc" > "$runs/rc.tmp" && mv -f "$runs/rc.tmp" "$runs/rc"
exit "$rc"
`, qRuns, shellQuote(t.cfg.Root+"/run.lock"), flockCmd,
		shellQuote(t.cfg.Root), shellQuote(fmt.Sprintf("%s/work/%s", t.cfg.Root, t.worktreeKey)), shellQuote(snapshotCommit),
		imgInspectBlock, qSession, depsCache, wpeEnv, qSession, depsCache, wpeEnv, gpuTimeoutEnv, strings.Join(groupArgs, " "))

	execStopPost := fmt.Sprintf(
		`mkdir -p %s && { echo "SERVICE_RESULT=${SERVICE_RESULT:-}"; echo "EXIT_CODE=${EXIT_CODE:-}"; echo "EXIT_STATUS=${EXIT_STATUS:-}"; } > "$1/systemd.result.tmp" && mv -f "$1/systemd.result.tmp" "$1/systemd.result"; ids=$(docker ps -aq --filter label=%s=%s 2>/dev/null || true); [ -z "$ids" ] || docker rm -f $ids >/dev/null 2>&1 || true`,
		qRuns, sessionLabel, qSession)
	runtimeSec := max(int64(runtimeBudget.Seconds()), 1)
	pathEnv := "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	script := fmt.Sprintf(`set -eu
runs=%s
mkdir -p "$runs" %s
rm -f "$runs/systemd.result" "$runs/rc" "$runs/lock.timeout" "$runs/lock.acquired" "$runs/unit.started" "$runs/oom.detected" "$runs/prepared" "$runs/prep.failed"
: > %s
touch %s
if [ "$(id -u)" -ne 0 ]; then
  export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
  export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"
  SRUN="systemd-run --user"
elif id ambi-ci >/dev/null 2>&1; then
  SRUN="systemd-run --uid=ambi-ci"
else
  SRUN="systemd-run"
fi
$SRUN --unit=%s --collect -p %s -p KillMode=control-group -p %s -p %s -p %s -p %s /bin/bash -c %s
`, qRuns, shellQuote(t.cfg.Root+"/sessions"), shellQuote(remoteLogFile), shellQuote(fmt.Sprintf("%s/sessions/%s.alive", t.cfg.Root, t.session)),
		shellQuote(unitName), shellQuote(fmt.Sprintf("RuntimeMaxSec=%ds", runtimeSec)),
		shellQuote("StandardOutput=append:"+remoteLogFile), shellQuote("StandardError=append:"+remoteLogFile),
		shellQuote("Environment=PATH="+pathEnv),
		shellQuote("ExecStopPost=-/bin/sh -c "+shellQuote(execStopPost)+" _ "+qRuns),
		shellQuote(innerScript))

	stdout, stderr, rc, runErr := t.runSSH(ctx, script, "bash -s")
	if runErr != nil || rc != 0 {
		if t.ctx.Err() != nil {
			return false, runErr
		}
		if rc == 255 || rc < 0 || runErr != nil {
			closeSSHControlMaster(t.hooks.sshBin, t.cfg.Host, t.controlPath, false)
			return true, nil
		}
		msg := sanitizeRemoteError(strings.TrimSpace(string(stderr) + "\n" + string(stdout)))
		if strings.Contains(msg, "already loaded") || strings.Contains(msg, "already exists") {
			return true, nil
		}
		return false, fmt.Errorf("systemd-run exit %d: %s", rc, msg)
	}
	return false, nil
}

type remotePollResult struct {
	sctlRC, execMainStatus, rcVal            int
	hasSctlRC, hasExecStatus, hasRC          bool
	loadState, activeState, subState, result string
	execMainCode, serviceResult              string
	lockTimeout, lockAcquired, unitStarted   bool
	oomDetected, prepared, prepFailed        bool
	newOffset                                int64
	summaryLines                             []string
}

const remoteSystemdEnv = `if [ "$(id -u)" -ne 0 ]; then
  export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
  export DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-unix:path=$XDG_RUNTIME_DIR/bus}"
  SCTL="systemctl --user"
else
  SCTL="systemctl"
fi`

func (t *remoteTask) pollRemoteUnit(unitName, runsDir, logFile string, offset int64) (remotePollResult, bool) {
	ctx, cancel := context.WithTimeout(t.ctx, t.hooks.actionTimeout)
	defer cancel()
	script := fmt.Sprintf(`set +e
mkdir -p %s
touch %s 2>/dev/null || true
%s
runs=%s
echo "__AMBI_STATE_BEGIN__"
sctl_out=$($SCTL show -p LoadState,ActiveState,SubState,Result,ExecMainCode,ExecMainStatus %s 2>&1)
printf '__AMBI_SCTL_RC__=%%s\n%%s\n' "$?" "$sctl_out"
echo "__AMBI_RESULT_FILE__"
[ -f "$runs/systemd.result" ] && cat "$runs/systemd.result" 2>/dev/null || true
echo "__AMBI_RC_FILE__"
[ -f "$runs/rc" ] && cat "$runs/rc" 2>/dev/null || true
for tag in lock.timeout:LOCK_TIMEOUT lock.acquired:LOCK_ACQUIRED unit.started:UNIT_STARTED oom.detected:OOM_DETECTED prepared:PREPARED prep.failed:PREP_FAILED; do
  if [ -f "$runs/${tag%%:*}" ]; then echo "__AMBI_${tag#*:}__=1"; else echo "__AMBI_${tag#*:}__=0"; fi
done
offset=%d; new_offset="$offset"; log_file=%s
if [ -f "$log_file" ]; then
  sz=$(wc -c < "$log_file" 2>/dev/null | tr -d '[:space:]')
  case "$sz" in ''|*[!0-9]*) ;; *) [ "$sz" -gt "$offset" ] && new_offset="$sz" ;; esac
fi
printf '__AMBI_LOG_OFFSET__=%%s\n__AMBI_SUMMARY_BEGIN__\n' "$new_offset"
if [ "$new_offset" -gt "$offset" ] && [ -f "$log_file" ]; then
  tail -c +"$((offset + 1))" "$log_file" 2>/dev/null | head -c "$((new_offset - offset))" | grep -E '^(container-test:|--- FAIL)|(^|[[:space:]])(FAIL|panic)([[:space:]:]|$)' | head -n 200 || true
fi
printf '__AMBI_SUMMARY_END__\n__AMBI_POLL_END__\n'
`, shellQuote(t.cfg.Root+"/sessions"), shellQuote(fmt.Sprintf("%s/sessions/%s.alive", t.cfg.Root, t.session)),
		remoteSystemdEnv, shellQuote(runsDir), shellQuote(unitName), offset, shellQuote(logFile))
	stdout, _, rc, err := t.runSSH(ctx, script, "bash -s")
	if err != nil || rc != 0 {
		return remotePollResult{}, false
	}
	return parsePollOutput(string(stdout), offset)
}

func parsePollOutput(raw string, prevOffset int64) (remotePollResult, bool) {
	if !strings.Contains(raw, "__AMBI_POLL_END__") {
		return remotePollResult{}, false
	}
	res := remotePollResult{newOffset: prevOffset}
	section := ""
	for line := range strings.Lines(raw) {
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "__AMBI_STATE_BEGIN__":
			section = "state"
			continue
		case line == "__AMBI_RESULT_FILE__":
			section = "result"
			continue
		case line == "__AMBI_RC_FILE__":
			section = "rc"
			continue
		case line == "__AMBI_SUMMARY_BEGIN__":
			section = "summary"
			continue
		case line == "__AMBI_SUMMARY_END__":
			section = ""
			continue
		case line == "__AMBI_POLL_END__":
			section = ""
			continue
		case strings.HasPrefix(line, "__AMBI_SCTL_RC__="):
			if n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "__AMBI_SCTL_RC__="))); err == nil {
				res.sctlRC = n
				res.hasSctlRC = true
			}
			continue
		case strings.HasPrefix(line, "__AMBI_LOCK_TIMEOUT__="):
			section = ""
			res.lockTimeout = strings.TrimPrefix(line, "__AMBI_LOCK_TIMEOUT__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_LOCK_ACQUIRED__="):
			section = ""
			res.lockAcquired = strings.TrimPrefix(line, "__AMBI_LOCK_ACQUIRED__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_UNIT_STARTED__="):
			section = ""
			res.unitStarted = strings.TrimPrefix(line, "__AMBI_UNIT_STARTED__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_OOM_DETECTED__="):
			section = ""
			res.oomDetected = strings.TrimPrefix(line, "__AMBI_OOM_DETECTED__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_PREPARED__="):
			section = ""
			res.prepared = strings.TrimPrefix(line, "__AMBI_PREPARED__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_PREP_FAILED__="):
			section = ""
			res.prepFailed = strings.TrimPrefix(line, "__AMBI_PREP_FAILED__=") == "1"
			continue
		case strings.HasPrefix(line, "__AMBI_LOG_OFFSET__="):
			section = ""
			if v, err := strconv.ParseInt(strings.TrimPrefix(line, "__AMBI_LOG_OFFSET__="), 10, 64); err == nil && v >= prevOffset {
				res.newOffset = v
			}
			continue
		}

		switch section {
		case "state":
			if k, v, ok := strings.Cut(line, "="); ok {
				switch k {
				case "LoadState":
					res.loadState = v
				case "ActiveState":
					res.activeState = v
				case "SubState":
					res.subState = v
				case "Result":
					res.result = v
				case "ExecMainCode":
					res.execMainCode = v
				case "ExecMainStatus":
					if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
						res.execMainStatus = n
						res.hasExecStatus = true
					}
				}
			}
		case "result":
			if k, v, ok := strings.Cut(line, "="); ok {
				if k == "SERVICE_RESULT" {
					res.serviceResult = strings.TrimSpace(v)
				}
			}
		case "rc":
			if v := strings.TrimSpace(line); v != "" {
				if n, err := strconv.Atoi(v); err == nil {
					res.rcVal = n
					res.hasRC = true
				}
			}
		case "summary":
			if line != "" {
				res.summaryLines = append(res.summaryLines, line)
			}
		}
	}
	if !res.hasSctlRC || res.sctlRC != 0 || res.loadState == "" || res.activeState == "" {
		return remotePollResult{}, false
	}
	return res, true
}

func isUnitRunningState(activeState string) bool {
	switch activeState {
	case "active", "activating", "reloading", "deactivating":
		return true
	default:
		return false
	}
}

func classifyRemoteUnitResult(poll remotePollResult, summaryLines []string) remoteOutcome {
	effResult := poll.serviceResult
	if effResult == "" {
		effResult = poll.result
	}

	// Lock wait exhaustion/timeout always precedes test outcomes and triggers fallback.
	if poll.lockTimeout ||
		(!poll.lockAcquired && effResult == "timeout") ||
		(!poll.lockAcquired && poll.hasRC && poll.rcVal == remoteLockTimeoutExitCode) ||
		(!poll.lockAcquired && poll.hasExecStatus && poll.execMainStatus == remoteLockTimeoutExitCode && !poll.hasRC) {
		return remoteOutcome{
			class:        remoteOutcomeInfraFail,
			rc:           2,
			summaryLines: summaryLines,
			note:         "timed out waiting for remote run.lock",
		}
	}

	// Host or container OOM takes absolute precedence over exit codes and never falls back.
	if poll.oomDetected || effResult == "oom-kill" {
		return remoteOutcome{
			class:        remoteOutcomeOOM,
			rc:           1,
			summaryLines: summaryLines,
			note:         "OOM (killed by host/cgroup OOM killer)",
		}
	}

	if effResult == "timeout" {
		return remoteOutcome{
			class:        remoteOutcomeTimeout,
			rc:           1,
			summaryLines: summaryLines,
			note:         "超时 (remote systemd unit RuntimeMaxSec exceeded)",
		}
	}

	if poll.loadState == "not-found" && effResult == "" && !poll.hasRC {
		return remoteOutcome{
			class:        remoteOutcomeInfraFail,
			rc:           2,
			summaryLines: summaryLines,
			note:         "remote transient unit disappeared without result",
		}
	}

	if poll.hasRC {
		if poll.prepFailed {
			return remoteOutcome{
				class:        remoteOutcomeTestFail,
				rc:           1,
				summaryLines: summaryLines,
				note:         fmt.Sprintf("remote prepare failed (exit %d)", poll.rcVal),
			}
		}
		switch poll.rcVal {
		case 0:
			return remoteOutcome{class: remoteOutcomePass, rc: 0, summaryLines: summaryLines}
		case 2:
			return remoteOutcome{class: remoteOutcomeAttention, rc: 2, summaryLines: summaryLines, note: "remote tests need attention"}
		default:
			return remoteOutcome{class: remoteOutcomeTestFail, rc: 1, summaryLines: summaryLines, note: fmt.Sprintf("remote tests failed (exit %d)", poll.rcVal)}
		}
	}

	// Without an explicit container-test exit code file, neither Result=success nor
	// non-zero exit/signal can prove whether tests ran to completion.
	return remoteOutcome{
		class:        remoteOutcomeInfraFail,
		rc:           2,
		summaryLines: summaryLines,
		note:         fmt.Sprintf("remote unit finished without unit rc (state=%s result=%s)", poll.activeState, effResult),
	}
}

func (t *remoteTask) fetchRemoteLogWithRetry(remoteLogFile string, deadline time.Time) ([]byte, error) {
	backoff := min(t.hooks.pollInterval, 2*time.Second)
	for {
		if t.ctx.Err() != nil {
			return nil, t.ctx.Err()
		}
		ctx, cancel := context.WithTimeout(t.ctx, max(t.hooks.actionTimeout, 60*time.Second))
		script := fmt.Sprintf(`set -e
if [ -f %s ]; then
  gzip -c %s
else
  echo "REMOTE_LOG_MISSING" >&2
  exit 4
fi
`, shellQuote(remoteLogFile), shellQuote(remoteLogFile))
		stdout, stderr, rc, err := t.runSSH(ctx, script, "bash -s")
		cancel()
		if err == nil && rc == 0 {
			zr, zErr := gzip.NewReader(bytes.NewReader(stdout))
			if zErr == nil {
				data, rErr := io.ReadAll(zr)
				cErr := zr.Close()
				if rErr == nil && cErr == nil {
					return data, nil
				}
				err = errors.Join(rErr, cErr)
			} else {
				err = zErr
			}
		} else if err == nil {
			err = fmt.Errorf("gzip fetch exit %d: %s", rc, strings.TrimSpace(string(stderr)))
		}

		closeSSHControlMaster(t.hooks.sshBin, t.cfg.Host, t.controlPath, false)
		now := t.runner.now()
		if !now.Before(deadline) {
			return nil, err
		}
		waitFor := min(backoff, deadline.Sub(now))
		if !sleepWithContext(t.ctx, waitFor) {
			return nil, t.ctx.Err()
		}
		backoff = min(backoff*2, t.hooks.reconnectMaxBackoff)
	}
}

func (t *remoteTask) saveFullLog(data []byte) (string, error) {
	if t.logDir == "" {
		return "", nil
	}
	for idx := 1; idx < 100; idx++ {
		name := "linux-gui.log"
		if idx > 1 {
			name = fmt.Sprintf("linux-gui-%d.log", idx)
		}
		path := filepath.Join(t.logDir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return "", err
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("too many linux-gui log files in %s", t.logDir)
}

func (t *remoteTask) resetFailedRemoteUnit(unitName string) {
	ctx, cancel := context.WithTimeout(context.Background(), t.hooks.stopTimeout)
	defer cancel()
	script := fmt.Sprintf("set +e\n%s\n$SCTL reset-failed %s >/dev/null 2>&1 || true\n", remoteSystemdEnv, shellQuote(unitName))
	_, _, _, _ = t.runSSH(ctx, script, "bash -s")
}

func (t *remoteTask) cleanupRemoteUnit() {
	t.mu.Lock()
	unitName := t.activeUnit
	t.activeUnit = ""
	t.mu.Unlock()
	if unitName != "" {
		t.stopSpecificRemoteUnit(unitName)
	}
}

func (t *remoteTask) stopSpecificRemoteUnit(unitName string) {
	closeSSHControlMaster(t.hooks.sshBin, t.cfg.Host, t.controlPath, false)
	ctx, cancel := context.WithTimeout(context.Background(), t.hooks.stopTimeout)
	defer cancel()
	script := fmt.Sprintf("set +e\n%s\n$SCTL stop %s >/dev/null 2>&1 || true\n$SCTL reset-failed %s >/dev/null 2>&1 || true\nids=$(docker ps -aq --filter label=%s=%s 2>/dev/null || true)\n[ -z \"$ids\" ] || docker rm -f $ids >/dev/null 2>&1 || true\n",
		remoteSystemdEnv, shellQuote(unitName), shellQuote(unitName), sessionLabel, shellQuote(t.session))
	_, _, _, _ = t.runSSH(ctx, script, "bash -s")
}

func (t *remoteTask) cleanupSSH() {
	closeSSHControlMaster(t.hooks.sshBin, t.cfg.Host, t.controlPath, true)
	if t.controlDir != "" {
		_ = os.RemoveAll(t.controlDir)
	}
}

func sshBaseArgs(controlPath string) []string {
	return []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=30",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=4",
		"-o", "ControlMaster=auto",
		"-o", "ControlPersist=600",
		"-o", "ControlPath=" + controlPath,
	}
}

func closeSSHControlMaster(sshBin, alias, controlPath string, forceRemove bool) {
	if sshBin == "" || alias == "" || controlPath == "" {
		return
	}
	runOp := func(op string, d time.Duration) (error, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		cmd := exec.CommandContext(ctx, sshBin, "-O", op, "-o", "BatchMode=yes",
			"-o", fmt.Sprintf("ConnectTimeout=%d", int(d.Seconds())), "-o", "ControlPath="+controlPath, alias)
		cmd.Cancel = func() error { return terminateProcess(cmd.Process) }
		cmd.WaitDelay = d
		err := cmd.Run()
		return err, errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	if err, _ := runOp("exit", 5*time.Second); err == nil {
		_ = os.Remove(controlPath)
		return
	}
	chkErr, timedOut := runOp("check", 2*time.Second)
	if (chkErr != nil && !timedOut) || forceRemove {
		_ = os.Remove(controlPath)
	}
}

func (t *remoteTask) runSSH(ctx context.Context, stdinText string, remoteCmd string) (stdout, stderr []byte, exitCode int, err error) {
	var stdinBytes []byte
	if stdinText != "" {
		stdinBytes = []byte(stdinText)
	}
	return t.runSSHBytes(ctx, stdinBytes, remoteCmd)
}

func (t *remoteTask) runSSHBytes(ctx context.Context, stdinBytes []byte, remoteCmd string) (stdout, stderr []byte, exitCode int, err error) {
	args := append(sshBaseArgs(t.controlPath), t.cfg.Host, remoteCmd)
	cmd := exec.CommandContext(ctx, t.hooks.sshBin, args...)
	if len(stdinBytes) > 0 {
		cmd.Stdin = bytes.NewReader(stdinBytes)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	// Do not put ssh in a new process group killed on return: OpenSSH spawns a
	// background ControlMaster daemon under ControlPersist=600 that must stay
	// alive across calls until cleanupSSH runs `ssh -O exit`.
	cmd.Cancel = func() error {
		return terminateProcess(cmd.Process)
	}
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Start(); err != nil {
		return nil, nil, 255, err
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			rc := exitErr.ExitCode()
			if rc == 255 || rc < 0 {
				return outBuf.Bytes(), errBuf.Bytes(), rc, waitErr
			}
			return outBuf.Bytes(), errBuf.Bytes(), rc, nil
		}
		return outBuf.Bytes(), errBuf.Bytes(), 255, waitErr
	}
	return outBuf.Bytes(), errBuf.Bytes(), 0, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func redactSensitiveValue(s string) string {
	s = sanitizeHomePathRe.ReplaceAllString(s, "/[REDACTED_HOME]")
	s = sanitizeIPv6Re.ReplaceAllString(s, "[REDACTED_IP]")
	return sanitizeIPv4Re.ReplaceAllString(s, "[REDACTED_IP]")
}

func formatRemoteReproduceLines(task *remoteTask) string {
	var b strings.Builder
	treeHash, snap, _, _, _, _, _ := task.snapshotInfo()
	if snap == "" {
		snap = "<snapshot>"
	}
	ref := remoteSnapshotRef(task.worktreeKey, treeHash)
	groups := strings.Join(task.groups, " ")
	if groups == "" {
		groups = "all"
	}
	wpeEnv := ""
	gpuTimeoutEnv := ""
	if task.runner != nil {
		if wpe := strings.TrimSpace(configGetenv(task.runner.Config)("AMBI_LINUX_WPE_IMAGE")); wpe != "" && validateLinuxContainerImage(wpe) == nil {
			wpeEnv = " AMBI_LINUX_WPE_IMAGE=" + shellQuote(redactSensitiveValue(wpe))
		}
		if d, ok := gpuTestTimeoutFromConfig(task.runner.Config); ok {
			gpuTimeoutEnv = " AMBI_GPU_TEST_TIMEOUT=" + shellQuote(d.String())
		}
	}
	reproEnv := wpeEnv + gpuTimeoutEnv
	safeRoot := redactSensitiveValue(task.cfg.Root)
	workTree := fmt.Sprintf("%s/work/%s", safeRoot, task.worktreeKey)
	lockFile := fmt.Sprintf("%s/run.lock", safeRoot)
	inner := fmt.Sprintf("git -C %s checkout -f --detach %s && git -C %s clean -fdx -e /third_party && cd %s && env AMBI_TEST_UNATTENDED=1 AMBI_AUTO_FETCH=0 AMBI_DEPENDENCIES_CACHE=%s%s scripts/linux/container-test.sh --arch amd64 %s",
		shellQuote(workTree), shellQuote(snap), shellQuote(workTree), shellQuote(workTree), shellQuote(safeRoot+"/deps-cache"), reproEnv, groups)
	remoteCmd := fmt.Sprintf("flock %s /bin/sh -c %s", shellQuote(lockFile), shellQuote(inner))
	fmt.Fprintf(&b, "reproduce on remote (%s):\n", task.cfg.Host)
	fmt.Fprintf(&b, "  # snapshot ref: %s\n", ref)
	fmt.Fprintf(&b, "  ssh %s %s\n", task.cfg.Host, shellQuote(remoteCmd))
	localPrefix := ""
	if reproEnv != "" {
		localPrefix = "env" + reproEnv + " "
	}
	fmt.Fprintf(&b, "reproduce locally (colima):\n")
	fmt.Fprintf(&b, "  %sscripts/linux/container-test.sh %s\n", localPrefix, groups)
	return b.String()
}

func formatRemoteReportBlock(task *remoteTask, out remoteOutcome) string {
	if task == nil {
		return ""
	}
	treeHash, snapshotCommit, _, fallback, prepared, _, fallbackUsed := task.snapshotInfo()
	sweepState, leftovers := task.sweepStatusInfo()
	var b strings.Builder
	fmt.Fprintf(&b, "remote_linux_host=%s\n", task.cfg.Host)
	fmt.Fprintf(&b, "remote_linux_arch=amd64\n")
	if treeHash != "" {
		fmt.Fprintf(&b, "remote_linux_tree=%s\n", treeHash)
	}
	if snapshotCommit != "" {
		fmt.Fprintf(&b, "remote_linux_snapshot=%s\n", snapshotCommit)
		fmt.Fprintf(&b, "remote_linux_ref=%s\n", remoteSnapshotRef(task.worktreeKey, treeHash))
	}
	if prepared {
		b.WriteString("remote_linux_prepared=1\n")
	}
	switch sweepState {
	case remoteSweepLeftovers:
		fmt.Fprintf(&b, "remote_linux_sweep=遗留 %s\n", sanitizeRemoteError(leftovers))
	case remoteSweepClean:
		b.WriteString("remote_linux_sweep=clean\n")
	case remoteSweepSkippedBusy:
		b.WriteString("remote_linux_sweep=skipped-busy\n")
	case remoteSweepFailed:
		b.WriteString("remote_linux_sweep=failed\n")
	default:
		b.WriteString("remote_linux_sweep=unrun\n")
	}
	fmt.Fprintf(&b, "remote_linux_class=%s\n", out.class)
	if out.logFetchErr != nil {
		fmt.Fprintf(&b, "remote_linux_log_fetch=failed (%s)\n", sanitizeRemoteError(out.logFetchErr.Error()))
	}
	if fallbackUsed || out.fallbackUsed {
		fbReason := out.fallbackNote
		if fbReason == "" {
			fbReason = out.note
		}
		fmt.Fprintf(&b, "remote_linux_fallback=已回退 (%s, strategy=%s)\n", sanitizeRemoteError(fbReason), fallback)
	} else if out.class == remoteOutcomeInfraFail {
		if out.fallbackNote != "" {
			fmt.Fprintf(&b, "remote_linux_fallback=unavailable (%s, strategy=%s)\n", sanitizeRemoteError(out.fallbackNote), fallback)
		} else {
			fmt.Fprintf(&b, "remote_linux_fallback=not-applied (strategy=%s)\n", fallback)
		}
	}
	return b.String()
}

func appendRemoteEnvReport(logDir, stepName string, task *remoteTask, out remoteOutcome) {
	if logDir == "" || task == nil {
		return
	}
	block := formatRemoteReportBlock(task, out)
	if block == "" {
		return
	}
	envPath := filepath.Join(logDir, "env.txt")
	existing, err := os.ReadFile(envPath)
	if err != nil {
		return
	}
	text := string(existing)
	marker := "# remote-linux\n"
	if stepName != "" {
		marker = fmt.Sprintf("# remote-linux (%s)\n", stepName)
	}
	if len(text) > 0 && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_ = writeFileAtomic(envPath, []byte(text+marker+block))
}
