package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

const benchGroupEnvPrefix = "AMBI_TEST_BENCH_GROUP_"

// knownEnvKeys lists every fixed AMBI_TEST_* setting recognized by the runner.
// Custom AMBI_TEST_BENCH_GROUP_<name> variables are recognized dynamically.
var knownEnvKeys = map[string]bool{
	"AMBI_TEST_STEPS":                 true,
	"AMBI_TEST_REV":                   true,
	"AMBI_TEST_FORCE":                 true,
	"AMBI_TEST_BENCH_FORCE":           true,
	"AMBI_TEST_BENCH_OUT":             true,
	"AMBI_TEST_LOCAL_CONFIG":          true,
	"AMBI_TEST_POLICY":                true,
	"AMBI_TEST_STEPS_COMMIT":          true,
	"AMBI_TEST_STEPS_STAGE":           true,
	"AMBI_TEST_STEPS_DAILY":           true,
	"AMBI_TEST_BENCH_HOSTS":           true,
	"AMBI_TEST_BASE":                  true,
	"AMBI_TEST_KEEP_GOING":            true,
	"AMBI_TEST_STATE_DIR":             true,
	"AMBI_TEST_KEEP_ENV":              true,
	"AMBI_TEST_LOCK_WAIT":             true,
	"AMBI_TEST_LOCK_FILE":             true,
	"AMBI_TEST_METRICS_ALL":           true,
	"AMBI_TEST_DAILY_REV":             true,
	"AMBI_TEST_DAILY_FETCH":           true,
	"AMBI_TEST_DAILY_MAX_AGE":         true,
	"AMBI_TEST_RACE_PATHS":            true,
	"AMBI_TEST_RACE_PATTERN":          true,
	"AMBI_TEST_NOTIFY_KNOWN":          true,
	"AMBI_TEST_NOTIFY_SKIP":           true,
	"AMBI_TEST_FUZZ_TESTS":            true,
	"AMBI_TEST_FUZZ_STEPS":            true,
	"AMBI_TEST_FUZZ_RANDOM_SEEDS":     true,
	"AMBI_TEST_FUZZ_TIMEOUT":          true,
	"AMBI_TEST_LAYOUTCHECK_PATHS":     true,
	"AMBI_TEST_LAYOUTCHECK_SEEDS":     true,
	"AMBI_TEST_LAYOUTCHECK_TIMEOUT":   true,
	"AMBI_TEST_STEP_TIMEOUT":          true,
	"AMBI_TEST_BENCH_GROUPS":          true,
	"AMBI_TEST_BENCH_ROUNDS":          true,
	"AMBI_TEST_BENCH_ALLOC_ROUNDS":    true,
	"AMBI_TEST_BENCH_NOISE_ROUNDS":    true,
	"AMBI_TEST_BENCH_GOMAXPROCS":      true,
	"AMBI_TEST_BENCH_FAIL_PCT":        true,
	"AMBI_TEST_BENCH_NOTE_PCT":        true,
	"AMBI_TEST_BENCH_NOISE_PCT":       true,
	"AMBI_TEST_BENCH_ALPHA":           true,
	"AMBI_TEST_BENCH_SHORT_NS":        true,
	"AMBI_TEST_BENCH_SHORT_TIME":      true,
	"AMBI_TEST_BENCH_REQUIRE_AC":      true,
	"AMBI_TEST_BENCH_MAX_LOAD":        true,
	"AMBI_TEST_BENCH_WAIT":            true,
	"AMBI_TEST_BENCH_COPY":            true,
	"AMBI_TEST_BENCHSTAT":             true,
	"AMBI_TEST_GUI_DARWIN":            true,
	"AMBI_TEST_GUI_LINUX":             true,
	"AMBI_TEST_GUI_WINDOWS":           true,
	"AMBI_TEST_GUI_PATHS":             true,
	"AMBI_TEST_GUI_PATHS_DARWIN":      true,
	"AMBI_TEST_GUI_PATHS_LINUX":       true,
	"AMBI_TEST_GUI_PATHS_WINDOWS":     true,
	"AMBI_TEST_PROFILE_ROUNDS":        true,
	"AMBI_TEST_LOADS":                 true,
	"AMBI_TEST_LOAD_DURATION":         true,
	"AMBI_TEST_GO_SHARDS":             true,
	"AMBI_TEST_MAX_PARALLEL":          true,
	"AMBI_TEST_SHARD_PLAN":            true,
	"AMBI_TEST_SHARD_SLICE":           true,
	"AMBI_TEST_REMOTE_LINUX":          true,
	"AMBI_TEST_REMOTE_LINUX_ROOT":     true,
	"AMBI_TEST_REMOTE_LINUX_FALLBACK": true,
}

// perRunEnvKeys have no repository default and are only exported/listed when
// explicitly provided by the environment or local config.
var perRunEnvKeys = map[string]bool{
	"AMBI_TEST_STEPS":        true,
	"AMBI_TEST_REV":          true,
	"AMBI_TEST_FORCE":        true,
	"AMBI_TEST_BENCH_FORCE":  true,
	"AMBI_TEST_BENCH_OUT":    true,
	"AMBI_TEST_LOCAL_CONFIG": true,
	"AMBI_TEST_SHARD_PLAN":   true,
	"AMBI_TEST_SHARD_SLICE":  true,
}

// emptyAllowedKeys may be explicitly overridden to "" in the environment or
// local config without falling back to the repository default.
var emptyAllowedKeys = map[string]bool{
	"AMBI_TEST_GUI_DARWIN":        true,
	"AMBI_TEST_GUI_LINUX":         true,
	"AMBI_TEST_GUI_WINDOWS":       true,
	"AMBI_TEST_GUI_PATHS":         true,
	"AMBI_TEST_GUI_PATHS_DARWIN":  true,
	"AMBI_TEST_GUI_PATHS_LINUX":   true,
	"AMBI_TEST_GUI_PATHS_WINDOWS": true,
	"AMBI_TEST_LAYOUTCHECK_PATHS": true,
	"AMBI_TEST_BENCH_COPY":        true,
	"AMBI_TEST_KEEP_ENV":          true,
	"AMBI_TEST_LOCK_WAIT":         true,
	"AMBI_TEST_LOCK_FILE":         true,
	"AMBI_TEST_NOTIFY_SKIP":       true,
	"AMBI_TEST_RACE_PATHS":        true,
	"AMBI_TEST_REMOTE_LINUX":      true,
}

// blockedKeepEnvKeys cannot be retained via AMBI_TEST_KEEP_ENV or local config
// because they destructively mutate persistent host/VM state in unattended runs.
var blockedKeepEnvKeys = map[string]bool{
	"AMBI_VM_REINSTALL": true,
}

// Config holds the resolved configuration after applying precedence:
// environment > local config (~/.config/ambi/test.conf) > manifest defaults.
type Config struct {
	Policy      string
	LocalConfig string

	// Settings holds every effective AMBI_TEST_* variable (including
	// AMBI_TEST_BENCH_GROUP_* and any provided per-run variables).
	Settings map[string]string

	// LocalKeepVars holds non-AMBI_TEST_ variables defined in the local config
	// that are allowed by AMBI_TEST_KEEP_ENV (for example AMBI_WGPU_LIB).
	LocalKeepVars map[string]string

	// CleanEnv is the sanitized process environment for child commands.
	CleanEnv []string

	// Cleared lists the AMBI_* environment variable names stripped by
	// sanitization, sorted alphabetically.
	Cleared []string
}

func (c *Config) Get(key string) string {
	return c.Settings[key]
}

func (c *Config) Int(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(c.Settings[key])
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q: %w", key, raw, err)
	}
	return v, nil
}

func (c *Config) Float(key string, fallback float64) (float64, error) {
	raw := strings.TrimSpace(c.Settings[key])
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s=%q: %w", key, raw, err)
	}
	return v, nil
}

func (c *Config) Fields(key string) []string {
	return strings.Fields(c.Settings[key])
}

// LoadConfig resolves settings from rawEnv, the local KEY=value config file,
// and the declarative manifest defaults.
func LoadConfig(manifest Manifest, rawEnv []string) (*Config, error) {
	envMap := parseEnvSlice(rawEnv)

	home := envMap["HOME"]
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	xdgState := envMap["XDG_STATE_HOME"]

	localPath := envMap["AMBI_TEST_LOCAL_CONFIG"]
	if localPath == "" && home != "" {
		localPath = filepath.Join(home, ".config", "ambi", "test.conf")
	}

	localVals, err := readLocalConfigFile(localPath)
	if err != nil {
		return nil, err
	}

	resolve := func(key, def string) string {
		trim := key == "AMBI_TEST_MAX_PARALLEL"
		if v, ok := envMap[key]; ok {
			if trim {
				v = strings.TrimSpace(v)
			}
			if v != "" || emptyAllowedKeys[key] {
				return v
			}
		}
		if v, ok := localVals[key]; ok {
			if trim {
				v = strings.TrimSpace(v)
			}
			if v != "" || emptyAllowedKeys[key] {
				return v
			}
		}
		return def
	}

	policyName := resolve("AMBI_TEST_POLICY", DefaultPolicy)
	policy, ok := findPolicy(manifest, policyName)
	if !ok {
		return nil, fmt.Errorf("unknown AMBI_TEST_POLICY=%q (dev or full)", policyName)
	}

	defaultStateDir := filepath.Join(home, ".local", "state", "ambi-test")
	if xdgState != "" {
		defaultStateDir = filepath.Join(xdgState, "ambi-test")
	}

	defaults := buildDefaults(manifest, policy, defaultStateDir)

	settings := make(map[string]string, len(defaults)+len(perRunEnvKeys))
	for k, def := range defaults {
		settings[k] = resolve(k, def)
	}

	// Per-run variables have no repository default; include them only when set.
	for k := range perRunEnvKeys {
		if v, ok := envMap[k]; ok && v != "" {
			settings[k] = v
		} else if v, ok := localVals[k]; ok && v != "" {
			settings[k] = v
		}
	}

	// Custom AMBI_TEST_BENCH_GROUP_<name> variables from local config and env.
	for k, v := range localVals {
		if isBenchGroupKey(k) {
			if _, exists := settings[k]; !exists {
				settings[k] = v
			}
		}
	}
	for k, v := range envMap {
		if isBenchGroupKey(k) {
			settings[k] = v
		}
	}

	keepSet := make(map[string]bool)
	for _, k := range strings.Fields(settings["AMBI_TEST_KEEP_ENV"]) {
		if blockedKeepEnvKeys[k] {
			continue
		}
		keepSet[k] = true
	}

	// Validate keys in local config so typos fail fast instead of being ignored.
	localKeepVars := map[string]string{}
	for k, v := range localVals {
		if blockedKeepEnvKeys[k] {
			return nil, fmt.Errorf("%s: %s cannot be set in local config (destructive in unattended runs)", localPath, k)
		}
		if isKnownTestKey(k) {
			continue
		}
		if keepSet[k] {
			localKeepVars[k] = v
			continue
		}
		return nil, fmt.Errorf("%s: unknown setting %q (expected an AMBI_TEST_* setting, AMBI_TEST_BENCH_GROUP_<name>, or a key in AMBI_TEST_KEEP_ENV)", localPath, k)
	}

	if v, ok := localKeepVars["AMBI_VM_DIR"]; ok && strings.TrimSpace(v) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("%s: AMBI_VM_DIR=%q: %w", localPath, v, err)
		}
		localKeepVars["AMBI_VM_DIR"] = abs
	}

	if err := validateRemoteLinuxSettings(settings); err != nil {
		return nil, err
	}
	if _, err := resolveMaxParallel(settings["AMBI_TEST_MAX_PARALLEL"], runtime.NumCPU()); err != nil {
		return nil, err
	}

	cleanEnv, cleared, err := sanitizeEnv(rawEnv, settings, localKeepVars, keepSet)
	if err != nil {
		return nil, err
	}
	if err := validateGPUTestTimeoutEnv(cleanEnv, keepSet); err != nil {
		return nil, err
	}

	return &Config{
		Policy:        policyName,
		LocalConfig:   localPath,
		Settings:      settings,
		LocalKeepVars: localKeepVars,
		CleanEnv:      cleanEnv,
		Cleared:       cleared,
	}, nil
}

func buildDefaults(manifest Manifest, policy PolicySpec, stateDir string) map[string]string {
	defaults := map[string]string{
		"AMBI_TEST_POLICY":                policy.Name,
		"AMBI_TEST_STEPS_COMMIT":          strings.Join(policy.Steps[TierCommit], " "),
		"AMBI_TEST_STEPS_STAGE":           strings.Join(policy.Steps[TierStage], " "),
		"AMBI_TEST_STEPS_DAILY":           strings.Join(policy.Steps[TierDaily], " "),
		"AMBI_TEST_BENCH_HOSTS":           strings.Join(policy.BenchHosts, " "),
		"AMBI_TEST_BASE":                  DefaultBase,
		"AMBI_TEST_KEEP_GOING":            DefaultKeepGoing,
		"AMBI_TEST_STATE_DIR":             stateDir,
		"AMBI_TEST_KEEP_ENV":              DefaultKeepEnv,
		"AMBI_TEST_LOCK_WAIT":             DefaultLockWait,
		"AMBI_TEST_LOCK_FILE":             DefaultLockFile,
		"AMBI_TEST_METRICS_ALL":           DefaultMetricsAll,
		"AMBI_TEST_DAILY_REV":             DefaultDailyRev,
		"AMBI_TEST_DAILY_FETCH":           DefaultDailyFetch,
		"AMBI_TEST_DAILY_MAX_AGE":         DefaultDailyMaxAge,
		"AMBI_TEST_RACE_PATHS":            strings.Join(DefaultRacePaths, " "),
		"AMBI_TEST_RACE_PATTERN":          DefaultRacePattern,
		"AMBI_TEST_NOTIFY_KNOWN":          DefaultNotifyKnown,
		"AMBI_TEST_NOTIFY_SKIP":           DefaultNotifySkip,
		"AMBI_TEST_FUZZ_TESTS":            DefaultFuzzTests,
		"AMBI_TEST_FUZZ_STEPS":            DefaultFuzzSteps,
		"AMBI_TEST_FUZZ_RANDOM_SEEDS":     DefaultFuzzRandomSeeds,
		"AMBI_TEST_FUZZ_TIMEOUT":          DefaultFuzzTimeout,
		"AMBI_TEST_LAYOUTCHECK_PATHS":     strings.Join(DefaultLayoutCheckPaths, " "),
		"AMBI_TEST_LAYOUTCHECK_SEEDS":     DefaultLayoutCheckSeeds,
		"AMBI_TEST_LAYOUTCHECK_TIMEOUT":   DefaultLayoutCheckTimeout,
		"AMBI_TEST_STEP_TIMEOUT":          DefaultStepTimeout,
		"AMBI_TEST_BENCH_ROUNDS":          DefaultBenchRounds,
		"AMBI_TEST_BENCH_ALLOC_ROUNDS":    DefaultBenchAllocRounds,
		"AMBI_TEST_BENCH_NOISE_ROUNDS":    DefaultBenchNoiseRounds,
		"AMBI_TEST_BENCH_GOMAXPROCS":      DefaultBenchGOMAXPROCS,
		"AMBI_TEST_BENCH_FAIL_PCT":        DefaultBenchFailPct,
		"AMBI_TEST_BENCH_NOTE_PCT":        DefaultBenchNotePct,
		"AMBI_TEST_BENCH_NOISE_PCT":       DefaultBenchNoisePct,
		"AMBI_TEST_BENCH_ALPHA":           DefaultBenchAlpha,
		"AMBI_TEST_BENCH_SHORT_NS":        DefaultBenchShortNS,
		"AMBI_TEST_BENCH_SHORT_TIME":      DefaultBenchShortTime,
		"AMBI_TEST_BENCH_REQUIRE_AC":      DefaultBenchRequireAC,
		"AMBI_TEST_BENCH_MAX_LOAD":        DefaultBenchMaxLoad,
		"AMBI_TEST_BENCH_WAIT":            DefaultBenchWait,
		"AMBI_TEST_BENCH_COPY":            DefaultBenchCopy,
		"AMBI_TEST_BENCHSTAT":             DefaultBenchstat,
		"AMBI_TEST_GUI_DARWIN":            DefaultGUIDarwin,
		"AMBI_TEST_GUI_LINUX":             DefaultGUILinux,
		"AMBI_TEST_GUI_WINDOWS":           DefaultGUIWindows,
		"AMBI_TEST_GUI_PATHS":             strings.Join(DefaultGUIPaths, " "),
		"AMBI_TEST_GUI_PATHS_DARWIN":      strings.Join(DefaultGUIPathsDarwin, " "),
		"AMBI_TEST_GUI_PATHS_LINUX":       strings.Join(DefaultGUIPathsLinux, " "),
		"AMBI_TEST_GUI_PATHS_WINDOWS":     strings.Join(DefaultGUIPathsWindows, " "),
		"AMBI_TEST_PROFILE_ROUNDS":        DefaultProfileRounds,
		"AMBI_TEST_LOADS":                 DefaultLoads,
		"AMBI_TEST_LOAD_DURATION":         DefaultLoadDuration,
		"AMBI_TEST_GO_SHARDS":             DefaultGoShards,
		"AMBI_TEST_MAX_PARALLEL":          DefaultMaxParallel,
		"AMBI_TEST_REMOTE_LINUX":          DefaultRemoteLinux,
		"AMBI_TEST_REMOTE_LINUX_ROOT":     DefaultRemoteLinuxRoot,
		"AMBI_TEST_REMOTE_LINUX_FALLBACK": DefaultRemoteLinuxFallback,
	}

	groupNames := make([]string, 0, len(manifest.BenchGroups))
	for _, g := range manifest.BenchGroups {
		if !g.OptIn {
			groupNames = append(groupNames, g.Name)
		}
		defaults[benchGroupEnvPrefix+g.Name] = g.SpecString()
	}
	defaults["AMBI_TEST_BENCH_GROUPS"] = strings.Join(groupNames, " ")
	return defaults
}

func readLocalConfigFile(path string) (map[string]string, error) {
	if path == "" {
		return map[string]string{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("read local config %s: %w", path, err)
	}
	defer f.Close()
	return ParseLocalConfig(f, path)
}

// ParseLocalConfig parses a plain KEY=value configuration file. Shell syntax
// from the old sourced bash config (such as ': "${AMBI_TEST_X:=value}"' or
// 'export KEY=value') is rejected with a migration hint.
func ParseLocalConfig(r io.Reader, path string) (map[string]string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	values := map[string]string{}
	lines := strings.Split(string(data), "\n")
	for i, raw := range lines {
		lineNo := i + 1
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, ":") || strings.HasPrefix(line, "export ") {
			return nil, fmt.Errorf("%s:%d: shell syntax is no longer supported; rewrite local config as plain KEY=value lines (D2092)", path, lineNo)
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: expected KEY=value line (D2092)", path, lineNo)
		}
		key = strings.TrimSpace(key)
		if !isValidEnvKey(key) {
			return nil, fmt.Errorf("%s:%d: invalid key %q; expected plain KEY=value (D2092)", path, lineNo, key)
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		values[key] = val
	}
	return values, nil
}

func isValidEnvKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func isBenchGroupKey(k string) bool {
	if !strings.HasPrefix(k, benchGroupEnvPrefix) {
		return false
	}
	name := strings.TrimPrefix(k, benchGroupEnvPrefix)
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isValid := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
		if !isValid {
			return false
		}
	}
	return true
}

func isKnownTestKey(k string) bool {
	return knownEnvKeys[k] || isBenchGroupKey(k)
}

func parseEnvSlice(raw []string) map[string]string {
	m := make(map[string]string, len(raw))
	for _, entry := range raw {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		m[k] = v
	}
	return m
}

func sanitizeEnv(rawEnv []string, settings, localKeep map[string]string, keepSet map[string]bool) ([]string, []string, error) {
	kept := make(map[string]string, len(rawEnv)+len(settings))
	var cleared []string
	clearedSeen := map[string]bool{}

	for _, entry := range rawEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if !strings.HasPrefix(k, "AMBI_") {
			kept[k] = v
			continue
		}
		if keepSet[k] && !blockedKeepEnvKeys[k] {
			kept[k] = v
			continue
		}
		if isKnownTestKey(k) {
			// Effective value comes from settings below.
			continue
		}
		if !clearedSeen[k] {
			clearedSeen[k] = true
			cleared = append(cleared, k)
		}
	}
	slices.Sort(cleared)

	// Apply local config values for AMBI_TEST_KEEP_ENV keys if not in env.
	for k, v := range localKeep {
		if blockedKeepEnvKeys[k] {
			continue
		}
		if _, exists := kept[k]; !exists {
			kept[k] = v
		}
	}

	// Canonicalize relative AMBI_VM_DIR once at load time so host probes and
	// child processes in detached worktrees always resolve the exact same cache.
	if vmDir, ok := kept["AMBI_VM_DIR"]; ok && strings.TrimSpace(vmDir) != "" {
		abs, err := filepath.Abs(strings.TrimSpace(vmDir))
		if err != nil {
			return nil, nil, fmt.Errorf("AMBI_VM_DIR=%q: %w", vmDir, err)
		}
		kept["AMBI_VM_DIR"] = abs
	}

	// Export all effective AMBI_TEST_* settings.
	for k, v := range settings {
		kept[k] = v
	}

	keys := slices.Sorted(maps.Keys(kept))
	clean := make([]string, 0, len(keys))
	for _, k := range keys {
		clean = append(clean, k+"="+kept[k])
	}
	return clean, cleared, nil
}

// ChildEnv returns the environment passed to external scripts invoked by the
// runner. It sets _AMBI_TEST_ENV_READY=1 so updated scripts skip re-loading
// config, sets AMBI_TEST_UNATTENDED=1 so child scripts fail with exit 2 instead
// of running interactive builds/downloads/reinstalls, and sets
// AMBI_TEST_LOCAL_CONFIG=/dev/null so older scripts checked out via AMBI_TEST_REV
// do not source the user's plain KEY=value file as bash.
func (c *Config) ChildEnv(extra ...string) []string {
	envMap := parseEnvSlice(c.CleanEnv)
	envMap["_AMBI_TEST_ENV_READY"] = "1"
	envMap["AMBI_TEST_UNATTENDED"] = "1"
	envMap["AMBI_TEST_LOCAL_CONFIG"] = os.DevNull
	delete(envMap, "AMBI_VM_REINSTALL")
	if _, ok := envMap["AMBI_GPU_ERROR_DIALOG"]; !ok {
		envMap["AMBI_GPU_ERROR_DIALOG"] = "0"
	}
	for _, kv := range extra {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	keys := slices.Sorted(maps.Keys(envMap))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

// SortedSettings returns all effective AMBI_TEST_* settings sorted by key.
func (c *Config) SortedSettings() []string {
	keys := slices.Sorted(maps.Keys(c.Settings))
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+c.Settings[k])
	}
	return lines
}

// FormatShellEnv formats unset/export shell statements for scripts/bench-ab.sh
// and scripts/verify-notify.sh when invoked standalone.
func (c *Config) FormatShellEnv() string {
	var b strings.Builder
	for _, k := range c.Cleared {
		fmt.Fprintf(&b, "unset %s\n", k)
	}
	keepKeys := slices.Sorted(maps.Keys(c.LocalKeepVars))
	for _, k := range keepKeys {
		// Only export local-config keep vars if not already set in env; CleanEnv
		// already has the resolved value.
		if val, ok := parseEnvSlice(c.CleanEnv)[k]; ok {
			fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(val))
		}
	}
	keys := slices.Sorted(maps.Keys(c.Settings))
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(c.Settings[k]))
	}
	fmt.Fprintf(&b, "export _AMBI_TEST_ENV_READY=1\n")
	return b.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func autoMaxParallel(numCPU int) int {
	switch {
	case numCPU < 8:
		return 2
	case numCPU < 12:
		return 3
	default:
		return 4
	}
}

func resolveMaxParallel(raw string, numCPU int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "auto" {
		return autoMaxParallel(numCPU), nil
	}
	k, err := strconv.Atoi(raw)
	if err != nil || k < 1 || strconv.Itoa(k) != raw {
		return 0, fmt.Errorf("AMBI_TEST_MAX_PARALLEL=%q: want auto or a positive integer", raw)
	}
	return k, nil
}

func validateGPUTestTimeoutEnv(cleanEnv []string, keepSet map[string]bool) error {
	if !keepSet["AMBI_GPU_TEST_TIMEOUT"] {
		return nil
	}
	raw := parseEnvSlice(cleanEnv)["AMBI_GPU_TEST_TIMEOUT"]
	if raw == "" {
		return nil
	}
	_, err := parseGPUTestTimeout(raw)
	return err
}
