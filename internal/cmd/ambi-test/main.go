// Command ambi-test runs ambi's tiered test suites, manages daily state and
// benchmark baselines, and exports the declarative test manifest (D2082, D2092).
//
// It is normally invoked through scripts/test.sh, which builds and caches the
// binary by source hash before exec'ing it:
//
//	scripts/test.sh [commit|stage|daily]
//	AMBI_TEST_STEPS="notify fuzz" scripts/test.sh
//	AMBI_TEST_REV=REV scripts/test.sh ...
//	scripts/test.sh bench BASE [GROUP...]
//	scripts/test.sh status
//	scripts/test.sh accept-bench [REV]
//	scripts/test.sh list [-json]
//	scripts/test.sh env [-sh]
//	scripts/test.sh lock-status [-wait|--wait]
//	scripts/test.sh gotest PASS [--- PASS]...
//	scripts/test.sh check-matrix
//	scripts/test.sh metrics-affected TARGET...
//	scripts/test.sh -h
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

const usageHeader = `Test tiers (D2082, D2092, D2094, D2095). Every parameter is an environment variable;
the manifest, defaults and policies live in internal/cmd/ambi-test.

  scripts/test.sh [commit|stage|daily]   run a tier (default commit)
  AMBI_TEST_STEPS="notify fuzz" scripts/test.sh
                                         run these steps instead
  AMBI_TEST_REV=REV scripts/test.sh ...  test REV in a temporary worktree
  scripts/test.sh bench BASE [GROUP...]  run ADR-009 §2.9 A/B benchmarks
                                         against BASE (same as scripts/bench-ab.sh)
  scripts/test.sh status                 the last daily run; exit 1 if it failed
  scripts/test.sh accept-bench [REV]     make REV (default the last daily
                                         revision) the daily benchmark baseline
  scripts/test.sh list [-json]           print the declarative manifest
  scripts/test.sh env [-sh]              print resolved, sanitized environment
  scripts/test.sh lock-status [-wait|--wait]
                                         report whether the exclusive lock is
                                         free (exit 0) or held (exit 2); -wait
                                         waits without holding LOCK_SH
  scripts/test.sh gotest PASS [--- PASS]...
      PASS: [NAME=VALUE]... [-race] [-timeout D] [-tags T] [-run R] [packages]
                                         go test passes run together, ./ui of
                                         each split across processes in one
                                         pool (D3403; used by check.sh)
  scripts/test.sh check-matrix           run the cross-platform vet/build/test-
                                         compile matrix with an in-memory VFS
                                         and dynamic core pool (used by check.sh)
  scripts/test.sh metrics-affected TARGET...
                                         list target packages affected by
                                         ambi_metrics including transitive deps
  scripts/test.sh -h                     this help, the steps, the settings

Exit 0: every step passed. 1: a step failed. 2: nothing failed, but a
person has to look: changes to explain, unjudged timing (noise/load/low-power),
manual real-window runs, benchmarks to judge on another machine.
130/143/129: interrupted by SIGINT/SIGTERM/SIGHUP (SIGHUP is left alone under
nohup); an interrupted run records no daily state.

Commands of the check, race, metrics, notify, fuzz, gui, profile-overhead
and loads steps run in their own process group. At AMBI_TEST_STEP_TIMEOUT
(0: no limit), or on one of those signals, the group gets SIGTERM and 15s
later SIGKILL; a timed-out step fails and the next steps still run. Containers that
a run starts carry the label ambi.test.session=<run> and are removed after
their step, also when it was stopped.`

func main() {
	os.Exit(runCLI(os.Args[1:], os.Environ(), ".", os.Stdout, os.Stderr))
}

func runCLI(args []string, rawEnv []string, repoDir string, stdout, stderr io.Writer) int {
	manifest := DefaultManifest()
	cfg, err := LoadConfig(manifest, rawEnv)
	if err != nil {
		fmt.Fprintf(stderr, "ambi-test: %v\n", err)
		return 1
	}

	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}

	switch cmd {
	case "-h", "--help", "help":
		printHelp(stdout, manifest, cfg)
		return 0

	case "list":
		return runList(stdout, stderr, manifest, cfg, args[1:])

	case "env":
		return runEnv(stdout, stderr, cfg, args[1:])

	case "lock-status":
		return runLockStatus(rawEnv, cfg, stdout, stderr, args[1:])

	case "gotest":
		return runGoTestCommand(args[1:], rawEnv, repoDir, cfg, stdout, stderr)

	case "check-matrix":
		return runCheckMatrixCommand(args[1:], rawEnv, repoDir, stdout, stderr)

	case "metrics-affected":
		return runMetricsAffectedCommand(args[1:], rawEnv, repoDir, stdout, stderr)

	case "status":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "ambi-test: status takes no arguments\n")
			return 1
		}
		runner, err := NewRunner(manifest, cfg, repoDir, stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "ambi-test: %v\n", err)
			return 1
		}
		return runner.CheckDailyStatus(stdout)

	case "bench":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: scripts/bench-ab.sh BASE [GROUP...]")
			return 1
		}
		runner, err := NewRunner(manifest, cfg, repoDir, stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "ambi-test: %v\n", err)
			return 1
		}
		return runner.RunBench(runner.RepoDir, args[1], args[2:], "", stdout)

	case "accept-bench":
		if len(args) > 2 {
			fmt.Fprintf(stderr, "ambi-test: accept-bench accepts at most one revision\n")
			return 1
		}
		runner, err := NewRunner(manifest, cfg, repoDir, stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "ambi-test: %v\n", err)
			return 1
		}
		revArg := ""
		if len(args) == 2 {
			revArg = args[1]
		}
		return runner.AcceptBench(revArg)

	case "", "commit", "stage", "daily":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "test.sh: unexpected arguments %q; see scripts/test.sh -h\n", strings.Join(args[1:], " "))
			return 1
		}
		runner, err := NewRunner(manifest, cfg, repoDir, stdout, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "ambi-test: %v\n", err)
			return 1
		}
		return runner.RunTier(cmd)

	default:
		fmt.Fprintf(stderr, "test.sh: unknown tier or command '%s'; see scripts/test.sh -h\n", cmd)
		return 1
	}
}

func printHelp(w io.Writer, manifest Manifest, cfg *Config) {
	fmt.Fprintln(w, usageHeader)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Steps:")
	for _, s := range manifest.Steps {
		fmt.Fprintf(w, "  %-17s %s\n", s.Name, s.Description)
	}
	fmt.Fprintf(w, "  %-17s alias for: %s\n", "gui-darwin", strings.Join(stepAliases["gui-darwin"], " "))
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Settings (policy %s):\n", cfg.Policy)
	for _, line := range cfg.SortedSettings() {
		fmt.Fprintf(w, "  %s\n", line)
	}
}

type listOutput struct {
	Policy      string              `json:"policy"`
	Policies    []PolicySpec        `json:"policies"`
	Steps       []StepSpec          `json:"steps"`
	BenchGroups []BenchGroup        `json:"bench_groups"`
	Bench       BenchPolicyDefaults `json:"bench"`
	Settings    map[string]string   `json:"settings"`
}

func runList(stdout, stderr io.Writer, manifest Manifest, cfg *Config, args []string) int {
	asJSON := false
	for _, a := range args {
		switch a {
		case "-json", "--json":
			asJSON = true
		default:
			fmt.Fprintf(stderr, "ambi-test list: unknown flag %q\n", a)
			return 1
		}
	}
	if asJSON {
		out := listOutput{
			Policy:      cfg.Policy,
			Policies:    manifest.Policies,
			Steps:       manifest.Steps,
			BenchGroups: manifest.BenchGroups,
			Bench:       manifest.Bench,
			Settings:    cfg.Settings,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "ambi-test list: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "Policy: %s\n\n", cfg.Policy)
	fmt.Fprintln(stdout, "Tiers:")
	for _, p := range manifest.Policies {
		fmt.Fprintf(stdout, "  %s:\n", p.Name)
		for _, t := range []Tier{TierCommit, TierStage, TierDaily} {
			fmt.Fprintf(stdout, "    %-7s %s\n", t, strings.Join(p.Steps[t], " "))
		}
	}
	fmt.Fprintln(stdout, "\nSteps:")
	for _, s := range manifest.Steps {
		excl := ""
		if s.Exclusive {
			excl = " [exclusive]"
		}
		hostsSuffix := ""
		if len(s.Hosts) > 0 {
			parts := make([]string, len(s.Hosts))
			for i, h := range s.Hosts {
				parts[i] = string(h)
			}
			hostsSuffix = " hosts=" + strings.Join(parts, ",")
		}
		fmt.Fprintf(stdout, "  %-17s host=%-7s trigger=%-11s%s%s\n", s.Name, s.Host, s.Trigger.Kind, hostsSuffix, excl)
	}
	return 0
}

func runEnv(stdout, stderr io.Writer, cfg *Config, args []string) int {
	asShell := false
	for _, a := range args {
		switch a {
		case "-sh", "--sh":
			asShell = true
		default:
			fmt.Fprintf(stderr, "ambi-test env: unknown flag %q\n", a)
			return 1
		}
	}
	if asShell {
		_, _ = io.WriteString(stdout, cfg.FormatShellEnv())
		return 0
	}
	for _, line := range cfg.SortedSettings() {
		fmt.Fprintln(stdout, line)
	}
	return 0
}

func runLockStatus(rawEnv []string, cfg *Config, stdout, stderr io.Writer, args []string) int {
	wait := false
	for _, a := range args {
		switch a {
		case "-wait", "--wait":
			wait = true
		default:
			fmt.Fprintf(stderr, "ambi-test lock-status: unknown flag %q\n", a)
			return 1
		}
	}
	lockPath := ResolveExclusiveLockPath(cfg)
	if !wait {
		held, meta, err := ProbeExclusiveLock(lockPath)
		if err != nil {
			fmt.Fprintf(stderr, "ambi-test lock-status: %v\n", err)
			return 1
		}
		if held {
			fmt.Fprintf(stdout, "lock: held (%s)\n", formatLockMeta(meta, time.Now()))
			return 2
		}
		fmt.Fprintln(stdout, "lock: free")
		return 0
	}

	lockWait, err := resolveRunnerLockWait(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "ambi-test lock-status: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, shutdownSignals()...)
	defer signal.Stop(sigCh)
	var (
		sigMu sync.Mutex
		sig   os.Signal
	)
	go func() {
		select {
		case s := <-sigCh:
			sigMu.Lock()
			sig = s
			sigMu.Unlock()
			cancel()
		case <-ctx.Done():
		}
	}()

	ownerPID := parseExclusiveOwnerPID(parseEnvSlice(rawEnv)[exclusiveOwnerPIDEnv])
	if err := waitUntilExclusiveLockFreeWith(ctx, lockPath, ownerPID, lockWait, defaultLockPollInterval, stderr, time.Now, nil); err != nil {
		sigMu.Lock()
		interrupted := sig
		sigMu.Unlock()
		if interrupted != nil {
			return signalExitCode(interrupted)
		}
		fmt.Fprintf(stderr, "ambi-test lock-status: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "lock: free")
	return 0
}
