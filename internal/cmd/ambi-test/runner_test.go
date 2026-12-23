package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMetricsAllKeepsRaceIncrementalPasses(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "internal", "cmd", "ambi-test", "gotest.go")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{OS: "windows", Config: &Config{Settings: map[string]string{"AMBI_TEST_METRICS_ALL": "1"}}}
	var calls [][]string
	r.ExecStep = func(_ string, env []string, _ io.Writer, argv []string) int {
		if len(env) != 0 {
			t.Errorf("incremental verification must be scoped to individual passes, got %v", env)
		}
		calls = append(calls, argv)
		return 0
	}
	if rc := r.runMetrics(&stepContext{workDir: dir, raceTriggered: true}, io.Discard); rc != 0 {
		t.Fatalf("metrics returned %d", rc)
	}
	want := []string{
		"scripts/test.sh", "gotest", "-race", "-count=1", "-tags", "ambi_metrics", "./ui", "./internal/gpu", "./internal/cmd/profile-summary",
		"---", "AMBI_VERIFY_INCREMENTAL=1", "-race", "-count=1", "-tags", "ambi_metrics", "-run",
		"^(TestThreadedRender|TestShutdownSkipsFontSystemClose|TestFallbackToInline|TestAgent|TestHeadlessClose|TestImageSource|TestImageURL|TestDerivedApplicationOwnership)", "./ui",
		"---", "AMBI_VERIFY_INCREMENTAL=1", "-race", "-count=1", "-tags", "ambi_metrics", "-run", "^TestIncrementalRandomChanges$/^threaded$", "./ui",
	}
	if len(calls) != 1 || !slices.Equal(calls[0], want) {
		t.Fatalf("metrics calls = %q, want one call %q", calls, want)
	}
}

func TestLinuxWPEBridgeKeepsNativeGroups(t *testing.T) {
	cmd := []string{"scripts/linux/container-test.sh", "all"}
	for _, tc := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"internal/platform/x11/platform_linux.go"}, []string{"x11", "x11-wm", "ime", "wpe"}},
		{[]string{"internal/platform/wayland/platform_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/linuxdesktop/atspi_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/x11/accessibility_linux.go", "internal/platform/linuxwpe/view_linux.go"}, []string{"x11", "x11-wm", "ime", "wpe"}},
		{[]string{"ui/runtime.go", "internal/platform/x11/platform_linux.go"}, []string{"all", "wpe"}},
		{[]string{"internal/platform/wayland/webview_linux.go"}, []string{"wpe"}},
		{[]string{"internal/platform/linuxdesktop/titlebar.go"}, []string{"all"}},
	} {
		plan, err := EvalGUI(true, tc.changed, "linux", DefaultGUIPaths, map[string][]string{"linux": DefaultGUIPathsLinux})
		if err != nil || !plan.RunLocal {
			t.Fatalf("EvalGUI(%v) = %+v, %v", tc.changed, plan, err)
		}
		got := narrowLinuxGUICmd(cmd, plan, true, tc.changed, DefaultGUIPathsLinux)
		if !slices.Equal(got[1:], tc.want) {
			t.Errorf("groups for %v = %v, want %v", tc.changed, got[1:], tc.want)
		}
	}
}

func TestBenchStepTimeoutOverridesZeroExit(t *testing.T) {
	ctx := &stepContext{tier: TierStage, logDir: t.TempDir()}
	var out bytes.Buffer
	r := &Runner{Config: &Config{}, Stdout: &out}
	r.RunBenchFunc = func(string, string, []string, string, io.Writer) int {
		<-ctx.ctx.Done()
		return 0
	}
	rc, note := r.runStepWithLog(t.Context(), time.Millisecond, "bench", ctx, ctx.logDir, nil)
	if rc != 1 || note != "timed out after 1ms" || !strings.Contains(out.String(), "AMBI_TEST_STEP_TIMEOUT") {
		t.Fatalf("rc = %d, note = %q, output = %s", rc, note, out.String())
	}
}
