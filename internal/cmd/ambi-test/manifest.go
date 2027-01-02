package main

// Host identifies the execution environment for a test step or suite: local OS,
// Linux containers (HostLinux), the Windows Arm64 QEMU VM (HostWindows), or
// multiple configured hosts (HostMulti).
type Host string

const (
	HostLocal   Host = "local"
	HostLinux   Host = "linux"
	HostWindows Host = "windows"
	HostMulti   Host = "multi"
)

// Tier identifies a test tier (D2082).
type Tier string

const (
	TierCommit Tier = "commit"
	TierStage  Tier = "stage"
	TierDaily  Tier = "daily"
)

// TriggerKind classifies when a conditional step runs.
type TriggerKind string

const (
	TriggerAlways      TriggerKind = "always"
	TriggerDepsOf      TriggerKind = "deps_of"
	TriggerPaths       TriggerKind = "paths"
	TriggerConcurrency TriggerKind = "concurrency"
)

// Trigger describes when a step runs relative to the changed files since the
// merge base with the base revision.
type Trigger struct {
	Kind        TriggerKind         `json:"kind"`
	Packages    []string            `json:"packages,omitempty"`
	Paths       []string            `json:"paths,omitempty"`
	OSPaths     map[string][]string `json:"os_paths,omitempty"`
	Pattern     string              `json:"pattern,omitempty"`
	Description string              `json:"description,omitempty"`
}

func Always() Trigger {
	return Trigger{Kind: TriggerAlways}
}

func DepsOf(pkgs ...string) Trigger {
	return Trigger{Kind: TriggerDepsOf, Packages: pkgs}
}

func Paths(globs ...string) Trigger {
	return Trigger{Kind: TriggerPaths, Paths: globs}
}

func OSPaths(common []string, byOS map[string][]string) Trigger {
	return Trigger{Kind: TriggerPaths, Paths: common, OSPaths: byOS}
}

func Concurrency(paths []string, pattern string) Trigger {
	return Trigger{Kind: TriggerConcurrency, Paths: paths, Pattern: pattern}
}

// ResourceMask classifies a step's execution resource constraints for the
// post-stage DAG scheduler.
type ResourceMask uint8

const (
	ResNone            ResourceMask = 0
	ResExclusive       ResourceMask = 1 << 0
	ResTimingSensitive ResourceMask = 1 << 1
	ResLocalHeavy      ResourceMask = 1 << 2
	ResLocalLinuxVM    ResourceMask = 1 << 3
	ResLocalWindowsVM  ResourceMask = 1 << 4
	ResLocalWindow     ResourceMask = 1 << 5
	ResRemoteLinux     ResourceMask = 1 << 6
	numResBits                      = 7
)

// StepSpec is the declarative specification of one named runner step.
type StepSpec struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Host        Host         `json:"host"`
	Hosts       []Host       `json:"hosts,omitempty"`
	Exclusive   bool         `json:"exclusive,omitempty"`
	Trigger     Trigger      `json:"trigger"`
	Resources   ResourceMask `json:"-"`
}

// PolicySpec defines the step lists and benchmark judging hosts for a policy
// ("dev" before first public release, "full" after release; D2082, D2092).
type PolicySpec struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Steps       map[Tier][]string `json:"steps"`
	BenchHosts  []string          `json:"bench_hosts"`
}

// BenchGroup defines one ADR-009 §2.9 benchmark group.
type BenchGroup struct {
	Name       string `json:"name"`
	Package    string `json:"package"`
	BenchTime  string `json:"bench_time"`
	BenchRegex string `json:"bench_regex"`
	OptIn      bool   `json:"opt_in,omitempty"`
}

// BenchPolicyDefaults exposes the benchmark gating parameters in the manifest.
type BenchPolicyDefaults struct {
	Rounds      int     `json:"rounds"`
	AllocRounds int     `json:"alloc_rounds"`
	NoiseRounds int     `json:"noise_rounds"`
	GOMAXPROCS  int     `json:"gomaxprocs"`
	FailPct     float64 `json:"fail_pct"`
	NotePct     float64 `json:"note_pct"`
	NoisePct    float64 `json:"noise_pct"`
	Alpha       string  `json:"alpha"`
	ShortNS     int     `json:"short_ns"`
	ShortTime   string  `json:"short_time"`
	MaxLoad     float64 `json:"max_load"`
	Wait        string  `json:"wait"`
}

// SpecString formats the group as "<package> <benchtime> <regex>", matching
// AMBI_TEST_BENCH_GROUP_<name>.
func (g BenchGroup) SpecString() string {
	return g.Package + " " + g.BenchTime + " " + g.BenchRegex
}

// Manifest is the declarative test inventory exported by `ambi-test list -json`.
type Manifest struct {
	Policies    []PolicySpec        `json:"policies"`
	Steps       []StepSpec          `json:"steps"`
	BenchGroups []BenchGroup        `json:"bench_groups"`
	Bench       BenchPolicyDefaults `json:"bench"`
}

// Default configuration values (D2082, D2092, D2094, D2095, D2097). Change defaults here
// only together with a D-block in docs/DECISIONS.md.
const (
	DefaultPolicy             = "dev"
	DefaultBase               = "origin/main"
	DefaultKeepGoing          = "1"
	DefaultKeepEnv            = "AMBI_WGPU_LIB AMBI_ACCESSKIT_LIB AMBI_LINUX_WPE_IMAGE AMBI_E2E_SHOTS AMBI_CHECK_JOBS AMBI_GPU_TEST_TIMEOUT"
	DefaultLockWait           = ""
	DefaultLockFile           = ""
	DefaultMetricsAll         = "0"
	DefaultDailyRev           = "origin/main"
	DefaultDailyFetch         = "1"
	DefaultDailyMaxAge        = "48"
	DefaultRacePattern        = `(^|[^A-Za-z0-9_.])go (func|[A-Za-z_][A-Za-z0-9_.]*(\[[^\]]+\])?\()|sync\.|sync/atomic|atomic\.|chan |<-|t\.Parallel\(\)|runtime\.LockOSThread|time\.AfterFunc\(|\.(R?Lock|TryR?Lock|Unlock|RUnlock|CompareAndSwap[A-Za-z0-9_]*)\(`
	DefaultNotifyKnown        = "scripts/verify-notify-known.txt"
	DefaultNotifySkip         = `^TestFrameClockWithoutPredictionIsCurrentTime$`
	DefaultFuzzTests          = `^TestIncrementalRandom`
	DefaultFuzzSteps          = "10000"
	DefaultFuzzRandomSeeds    = "1"
	DefaultFuzzTimeout        = "60m"
	DefaultLayoutCheckSeeds   = "10000"
	DefaultLayoutCheckTimeout = "30m"
	DefaultStepTimeout        = "4h"
	DefaultBenchRounds        = "10"
	DefaultBenchAllocRounds   = "5"
	DefaultBenchNoiseRounds   = "20"
	DefaultBenchGOMAXPROCS    = "2"
	DefaultBenchFailPct       = "10"
	DefaultBenchNotePct       = "5"
	DefaultBenchNoisePct      = "8"
	DefaultBenchAlpha         = "0.05"
	DefaultBenchShortNS       = "50000"
	DefaultBenchShortTime     = "5000x"
	DefaultBenchRequireAC     = "0"
	DefaultBenchMaxLoad       = "3.0"
	DefaultBenchWait          = "10m"
	DefaultBenchCopy          = ""
	DefaultBenchstat          = "go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261117185222-4febdb082b2c"
	DefaultGUIDarwin          = "scripts/mac-gui-check.sh"
	DefaultGUILinux           = "scripts/linux/container-test.sh all"
	DefaultGUIWindows         = "scripts/windows/vm-test.sh ./internal/gpu/... ./internal/platform/win32 ./e2e"
	DefaultProfileRounds      = "10"
	DefaultLoads              = "scripts/load-matrix.sh local"
	DefaultLoadDuration       = "20s"
	// DefaultGoShards is the shard count of gotest (D3403): auto is
	// min(4, CPUs/4, memory limit); 1 runs go test unsharded.
	DefaultGoShards = "auto"

	// DefaultMaxParallel is the local DAG concurrency limit: auto derives 2..4
	// from logical CPU count; 1 disables DAG concurrency and remote prestart.
	DefaultMaxParallel = "auto"

	// Remote Linux host defaults (ADR-098 §5.2, Q12 A).
	DefaultRemoteLinux         = ""
	DefaultRemoteLinuxRoot     = "/var/lib/ambi-ci"
	DefaultRemoteLinuxFallback = "local"
)

var (
	renderGPUEntrypoints = []string{
		"ImageUpdateRender", "LayerComposite", "LayerCompositePerspective",
		"RenderFrame", "RenderBatchedGrid", "RenderNestedRoundedClips",
	}

	DefaultRacePaths = []string{
		"internal/platform/",
		"internal/gpu/",
		"internal/text/",
		"agent/",
		"internal/cmd/",
		"go.mod",
		"go.sum",
	}

	DefaultGUIPaths = []string{
		`internal/platform/(appearance|clipboard_data|external_event|external_event_off|external_event_on|ffi_guard|file_handle|frame_signal_off|frame_signal_on|geometry|input_time|input_time_off|input_time_on|insets|locale|menu_helpers|paste|platform|preferences|process_name|text_session|titlebar|tray_panel|uri_list)\.go$`,
		`internal/platform/singleinstance/(peercred_[^/]+|singleinstance(|_other|_unix|_windows))\.go$`,
		`internal/platform/accesskit/`,
		`internal/gpu/`,
		`internal/inputinject/(chord|inputinject|other)\.go$`,
		`internal/cmd/inputprobe/main\.go$`,
		`internal/platform/outbound_barrier\.go$`,
		`internal/platform/shell_share\.go$`,
		`internal/text/`,
		`internal/nativedeps/manifest\.go$`,
		`cmd/ambi-dependencies/(fetch|main|rangezip|lock_(unix|windows|other)|swap_(darwin|linux|other))\.go$`,
		`e2e/`,
		`ui/platform_handler\.go$`,
		`ui/platform_other\.go$`,
		`ui/runtime\.go$`,
		`ui/app\.go$`,
		`ui/frameclock\.go$`,
		`ui/editor_ime\.go$`,
		`ui/accessibility_text\.go$`,
		`ui/semantics\.go$`,
		`ui/window_(appearance|controls|geometry|modality)\.go$`,
		`ui/agentlisten(|_other|_unix)\.go$`,
		`ui/webview(|_dialog|_popup|_screenshot)\.go$`,
		`ui/tray(|_panel)\.go$`,
		`ui/gpu_(backend|context(|_metrics|_present)|dialog(|_other)|error|lifecycle|metal_unsupported|none|profile_context|wgpu)\.go$`,
		`ui/render_(executor|scope_other|threaded|watchdog)\.go$`,
		`ui/screenshot_(context|none)\.go$`,
		`ui/(notification|clipboard|dialog|shell|system_integration|appearance|locale|preferences|displays)\.go$`,
		`scripts/lib/`,
		`scripts/fetch-`,
	}

	DefaultGUIPathsDarwin = []string{
		`internal/inputinject/darwin\.go$`,
		`internal/platform/darwin/`,
		`ui/gpu_metal_darwin\.go$`,
		`ui/platform_darwin\.go$`,
		`ui/render_scope_darwin\.go$`,
		`scripts/mac-`,
	}

	DefaultGUIPathsLinux = []string{
		`internal/inputinject/x11_linux\.go$`,
		`internal/platform/x11/`,
		`internal/platform/wayland/`,
		`internal/platform/linuxdesktop/`,
		`internal/platform/linuxwpe/`,
		`internal/platform/sni/`,
		`ui/platform_linux\.go$`,
		`scripts/linux/`,
	}

	DefaultGUIPathsWindows = []string{
		`internal/inputinject/windows\.go$`,
		`internal/platform/win32/`,
		`ui/.*_windows\.go$`,
		`scripts/windows/`,
	}

	DefaultLayoutCheckPaths = []string{
		`internal/layout/`,
		`ui/build\.go$`,
		`ui/icon\.go$`,
		`ui/image\.go$`,
		`ui/incremental_layout\.go$`,
	}

	DefaultBenchGroups = []BenchGroup{
		{
			Name:       "frame",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(Frame|HoverFrame|MotionFrame200|MotionFrame200Still|SpinnerFrame|BusyWindowRebuild|LargeTreeLabel|LargeTreeRowViews|LargeTreeRowViewsAX|LargeTreeRestart|LargeTreeHover|ListHover|LargeTreeHoverTransition|ImageFrame|LargeTreeComponents|LargeTreeClickRowViews|LargeTreeClickRowViewsSameFrame|ForEachRowUpdate|ForEachSpliceInsert|ForEachSpliceRemove)$`,
		},
		{
			Name:       "value",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(LargeTreeLabelValue|LargeTreeClickValue|LargeTreeSharedValue)$`,
		},
		{
			Name:       "owner",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkLargeTreeValueOwner$/^(Plain|Reading)$/^3000$`,
		},
		{
			Name:       "scroll",
			Package:    "ui",
			BenchTime:  "20000x",
			BenchRegex: `^BenchmarkListScroll$`,
		},
		{
			Name:       "trading",
			Package:    "internal/loads/trading",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkTrading$`,
		},
		{
			Name:       "date",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(DateControls|RangeCalendarFlip)$`,
		},
		{
			Name:       "select",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(LargeTreeSelectRowViews|LargeTreeSelectRowValue|LargeTreeSelectDerived|LargeTreeSelectValue|LargeTreeSelect30000)$`,
			OptIn:      true,
		},
		{
			Name:       "observable",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(LargeTreeLabelDerived|LargeTreeLabelDerivedCutoff|DerivedChain|DerivedDiamond|LargeTreeSelectDerived|LargeTreeKeySelector|KeySelectorMixed|LargeTreeOwnerRender|LargeTreeOwnerRenderObserved|LargeTreeColorBinding|LargeTreeLabelBinding|ObservableFramePhases|ObservableClickFrameWork|ModelRowUpdate|ModelInsert)$`,
			OptIn:      true,
		},
		{
			Name:       "toolbar",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(ToolbarFrame|ControlMotionFrame|TabsBuildLayout|SplitDragStep|SplitWindowResize|RadioGroupFrame|SearchFieldEdit|ColorPickerDrag)$`,
			OptIn:      true,
		},
		{
			Name:       "grid",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(GridFormFrame|GridFormLabel|GridViewFrames|GridViewScrollMotion|TableCollectionFrames)$`,
			OptIn:      true,
		},
		{
			Name:       "layout",
			Package:    "internal/layout",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(RebuildAndCompute|GridForm|FlexForm|GridCards)$`,
			OptIn:      true,
		},
		{
			Name:       "text",
			Package:    "internal/text",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark`,
			OptIn:      true,
		},
		{
			Name:       "scroll_extra",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(ListWheel3000|ListWheel3000AutoHide|ScrollbarTransientFrame|ScrollbarFlashRepaint|ListSmooth3000|ListSmoothCorrection3000)$`,
			OptIn:      true,
		},
		{
			Name:       "canvas",
			Package:    "ui",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(CanvasValueFrame|Topology.*|RoundedCornersFrame)$`,
			OptIn:      true,
		},
		{
			Name:       "chart",
			Package:    "chart",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark(HoverLine|HoverArea|FirstDrawLine|FirstDrawArea|XYChartSummary|ChartPathScroll)$`,
			OptIn:      true,
		},
		{
			Name:       "chart_cold_scroll",
			Package:    "chart",
			BenchTime:  "3x",
			BenchRegex: `^BenchmarkChartNineGridColdScroll$`,
			OptIn:      true,
		},
		{
			Name:       "paint",
			Package:    "internal/paint",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark`,
			OptIn:      true,
		},
		{
			Name:       "svg",
			Package:    "internal/svg",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark`,
			OptIn:      true,
		},
		{
			Name:       "images",
			Package:    "internal/loads/images",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark`,
			OptIn:      true,
		},
		{
			Name:       "render",
			Package:    "internal/gpu",
			BenchTime:  "30x",
			BenchRegex: `^Benchmark`,
			OptIn:      true,
		},
		{
			Name:       "load_scroll",
			Package:    "internal/loads/scroll",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkScroll$`,
			OptIn:      true,
		},
		{
			Name:       "load_hover",
			Package:    "internal/loads/hover",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkHover$`,
			OptIn:      true,
		},
		{
			Name:       "load_textedit",
			Package:    "internal/loads/textedit",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkTextEdit$`,
			OptIn:      true,
		},
		{
			Name:       "load_discrete",
			Package:    "internal/loads/discrete",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkDiscrete$`,
			OptIn:      true,
		},
		{
			Name:       "load_motion",
			Package:    "internal/loads/motion",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkMotion$`,
			OptIn:      true,
		},
		{
			Name:       "load_rebuild",
			Package:    "internal/loads/rebuild",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkRebuild$`,
			OptIn:      true,
		},
		{
			Name:       "load_resize",
			Package:    "internal/loads/resize",
			BenchTime:  "30x",
			BenchRegex: `^BenchmarkResize$`,
			OptIn:      true,
		},
	}

	DefaultPolicies = []PolicySpec{
		{
			Name:        "dev",
			Description: "Temporary process before the first public release (D2082): runs conditional checks on stage and full regression on daily.",
			Steps: map[Tier][]string{
				TierCommit: {"check"},
				TierStage:  {"daily-status", "bench", "race-if-touched", "metrics", "layoutcheck-if-touched", "notify", "fuzz", "gui-if-touched"},
				TierDaily:  {"race", "metrics", "layoutcheck", "notify", "fuzz-explore", "bench"},
			},
			BenchHosts: []string{"darwin/arm64"},
		},
		{
			Name:        "full",
			Description: "Full-strength process starting point after public release (D2082): always runs race, fuzz-explore, gui, and daily profile-overhead.",
			Steps: map[Tier][]string{
				TierCommit: {"check"},
				TierStage:  {"daily-status", "bench", "race", "metrics", "layoutcheck", "notify", "fuzz-explore", "gui"},
				TierDaily:  {"race", "metrics", "layoutcheck", "notify", "fuzz-explore", "bench", "profile-overhead"},
			},
			BenchHosts: []string{"darwin/arm64", "linux/amd64", "linux/arm64"},
		},
	}
)

// DefaultManifest builds the declarative manifest from the Go tables above.
func DefaultManifest() Manifest {
	benchPkgs := make([]string, 0, len(DefaultBenchGroups))
	seen := map[string]bool{}
	for _, g := range DefaultBenchGroups {
		if g.OptIn {
			continue
		}
		if !seen[g.Package] {
			seen[g.Package] = true
			benchPkgs = append(benchPkgs, "./"+g.Package)
		}
	}

	steps := []StepSpec{
		{
			Name:        "check",
			Description: "scripts/check.sh",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResTimingSensitive,
		},
		{
			Name:        "race",
			Description: "RACE=1 scripts/check.sh",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResTimingSensitive,
		},
		{
			Name:        "race-if-touched",
			Description: "race when the changes touch AMBI_TEST_RACE_PATHS or a Go file using concurrency (AMBI_TEST_RACE_PATTERN), else check",
			Host:        HostLocal,
			Trigger:     Concurrency(DefaultRacePaths, DefaultRacePattern),
			Resources:   ResTimingSensitive,
		},
		{
			Name:        "metrics",
			Description: "AST-discovered ambi_metrics tests in ./ui and ./internal/gpu (AMBI_TEST_METRICS_ALL=1 for full ./ui), platform frame-signal and ambi_metrics presentation-feedback tests, ./internal/cmd/profile-summary, and stage minimal concurrency -race intersection when race ran; all in one scripts/test.sh gotest call (D3411)",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResTimingSensitive,
		},
		{
			Name:        "layoutcheck",
			Description: "go test -tags ambi_layoutcheck ./internal/layout (with AMBI_LAYOUT_SEEDS=AMBI_TEST_LAYOUTCHECK_SEEDS) and ./ui (ADR-097)",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResLocalHeavy,
		},
		{
			Name:        "layoutcheck-if-touched",
			Description: "layoutcheck when changes touch AMBI_TEST_LAYOUTCHECK_PATHS (ADR-097)",
			Host:        HostLocal,
			Trigger:     Paths(DefaultLayoutCheckPaths...),
			Resources:   ResLocalHeavy,
		},
		{
			Name:        "notify",
			Description: "scripts/verify-notify.sh: AMBI_VERIFY_NOTIFY against the known-failure list",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResTimingSensitive,
		},
		{
			Name:        "fuzz",
			Description: "the long random tests (AMBI_TEST_FUZZ_*) with fixed seeds",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResLocalHeavy,
		},
		{
			Name:        "fuzz-explore",
			Description: "fuzz plus AMBI_TEST_FUZZ_RANDOM_SEEDS fresh seeds",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResLocalHeavy,
		},
		{
			Name:        "bench",
			Description: "ADR-009 §2.9 A/B benchmarks against AMBI_TEST_BASE (daily: the daily baseline), splitting allocation and timing judgment with noise gate (D2094)",
			Host:        HostLocal,
			Exclusive:   true,
			Trigger:     DepsOf(benchPkgs...),
			Resources:   ResExclusive,
		},
		{
			Name:        "gui",
			Description: "real-window suites concurrently across ready hosts (local OS, Linux container, Windows VM via AMBI_TEST_GUI_<OS>)",
			Host:        HostMulti,
			Hosts:       []Host{HostLocal, HostLinux, HostWindows},
			Trigger:     Always(),
			Resources:   ResNone,
		},
		{
			Name:        "gui-if-touched",
			Description: "affected real-window suites across ready hosts when changes touch AMBI_TEST_GUI_PATHS*; reports unready OSes for manual run",
			Host:        HostMulti,
			Hosts:       []Host{HostLocal, HostLinux, HostWindows},
			Trigger: OSPaths(DefaultGUIPaths, map[string][]string{
				"darwin":  DefaultGUIPathsDarwin,
				"linux":   DefaultGUIPathsLinux,
				"windows": DefaultGUIPathsWindows,
			}),
			Resources: ResNone,
		},
		{
			Name:        "gui-darwin-hidden",
			Description: "macOS offscreen GPU, hidden real-window, and metrics checks (AMBI_MAC_GUI_SCOPE=hidden; runs concurrently with heavy local steps and VMs)",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResLocalHeavy,
		},
		{
			Name:        "gui-darwin-visible",
			Description: "macOS visible real-window and e2e checks (AMBI_MAC_GUI_SCOPE=visible; runs after concurrent heavy steps and VMs on a quiet desktop)",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResLocalWindow,
		},
		{
			Name:        "daily-status",
			Description: "the last daily run on this machine passed",
			Host:        HostLocal,
			Trigger:     Always(),
			Resources:   ResNone,
		},
		{
			Name:        "profile-overhead",
			Description: "scripts/profile-selfcheck.sh AMBI_TEST_PROFILE_ROUNDS",
			Host:        HostLocal,
			Exclusive:   true,
			Trigger:     Always(),
			Resources:   ResExclusive,
		},
		{
			Name:        "loads",
			Description: "AMBI_TEST_LOADS: representative loads in real windows for AMBI_TEST_LOAD_DURATION each, judged against the performance goals in matrix.md (D1171); in no policy",
			Host:        HostLocal,
			Exclusive:   true,
			Trigger:     Always(),
			Resources:   ResExclusive,
		},
	}

	return Manifest{
		Policies:    DefaultPolicies,
		Steps:       steps,
		BenchGroups: DefaultBenchGroups,
		Bench: BenchPolicyDefaults{
			Rounds:      10,
			AllocRounds: 5,
			NoiseRounds: 20,
			GOMAXPROCS:  2,
			FailPct:     10,
			NotePct:     5,
			NoisePct:    8,
			Alpha:       DefaultBenchAlpha,
			ShortNS:     50000,
			ShortTime:   DefaultBenchShortTime,
			MaxLoad:     3.0,
			Wait:        DefaultBenchWait,
		},
	}
}

func findPolicy(m Manifest, name string) (PolicySpec, bool) {
	for _, p := range m.Policies {
		if p.Name == name {
			return p, true
		}
	}
	return PolicySpec{}, false
}

func findStep(m Manifest, name string) (StepSpec, bool) {
	for _, s := range m.Steps {
		if s.Name == name {
			return s, true
		}
	}
	return StepSpec{}, false
}

// stepAliases expands legacy or shorthand step names into canonical manifest
// steps during step resolution and daily plan calculation.
var stepAliases = map[string][]string{
	"gui-darwin": {"gui-darwin-hidden", "gui-darwin-visible"},
}

func expandStepAliases(steps []string) []string {
	out := make([]string, 0, len(steps))
	for _, s := range steps {
		if alias, ok := stepAliases[s]; ok {
			out = append(out, alias...)
			continue
		}
		out = append(out, s)
	}
	return out
}

func isMultiHostGUIStep(name string) bool {
	return name == "gui" || name == "gui-if-touched"
}

func isDarwinGUIStep(name string) bool {
	return name == "gui-darwin-hidden" || name == "gui-darwin-visible"
}

func isAnyGUIStep(name string) bool {
	return isMultiHostGUIStep(name) || isDarwinGUIStep(name)
}

// orderExclusiveBeforeGUI enforces that whenever exclusive steps (such as bench
// or profile-overhead) co-occur with GUI steps, any GUI step that appeared
// earlier is moved stably right after the last exclusive step so heavy
// container/VM or window runs never precede noise-sensitive measurements.
func orderExclusiveBeforeGUI(m Manifest, steps []string) []string {
	lastExcl := -1
	hasGUIBeforeExcl := false
	for i, s := range steps {
		if spec, ok := findStep(m, s); ok && spec.Exclusive {
			lastExcl = i
		}
	}
	if lastExcl < 0 {
		return append([]string(nil), steps...)
	}
	for i := range lastExcl {
		if isAnyGUIStep(steps[i]) {
			hasGUIBeforeExcl = true
			break
		}
	}
	if !hasGUIBeforeExcl {
		return append([]string(nil), steps...)
	}
	out := make([]string, 0, len(steps))
	deferredGUI := make([]string, 0, 2)
	for i, s := range steps {
		if i < lastExcl && isAnyGUIStep(s) {
			deferredGUI = append(deferredGUI, s)
			continue
		}
		out = append(out, s)
		if i == lastExcl {
			out = append(out, deferredGUI...)
		}
	}
	return out
}
