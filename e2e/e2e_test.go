package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/linuxsong/ambi/agent"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type appProc struct {
	cmd     *exec.Cmd
	client  *agent.Client
	stdinW  *os.File
	stdoutR *os.File
	stderr  *syncBuffer
	done    chan struct{}
	exitErr error
}

func inheritedBuildTags() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == "-tags" {
			return s.Value
		}
	}
	return ""
}

func splitGoTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
}

// mergeGoTags inherits only ambi_metal_native and ambi_d3d11_native from
// inherited, appends variant tags, deduplicates in order, and returns a
// single comma-separated -tags value (or empty when none apply).
func mergeGoTags(inherited, variant string) string {
	var out []string
	for _, tok := range splitGoTags(inherited) {
		switch tok {
		case "ambi_metal_native", "ambi_d3d11_native":
			if !slices.Contains(out, tok) {
				out = append(out, tok)
			}
		}
	}
	for _, tok := range splitGoTags(variant) {
		if !slices.Contains(out, tok) {
			out = append(out, tok)
		}
	}
	return strings.Join(out, ",")
}

func prebuiltBinaryName(pkg, variant string) string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return strings.ReplaceAll(pkg, "/", "_") + "." + variant + ext
}

func buildGoArgs(inherited, tag, out, pkg string) []string {
	tags := mergeGoTags(inherited, tag)
	return []string{"build", "-tags", tags, "-o", out, "./" + pkg}
}

func buildVariant(tb testing.TB, pkg, tag, variant string) string {
	tb.Helper()
	name := prebuiltBinaryName(pkg, variant)
	if dir := os.Getenv("AMBI_E2E_BIN"); dir != "" {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			tb.Fatalf("prebuilt e2e binary missing: %s (err=%v)", path, err)
		}
		return path
	}

	out := filepath.Join(tb.TempDir(), name)
	args := buildGoArgs(inheritedBuildTags(), tag, out, pkg)

	cmd := exec.Command("go", args...)
	cmd.Dir = ".."
	output, err := cmd.CombinedOutput()
	if err != nil {
		tb.Fatalf("go %s failed: %v\n%s", strings.Join(args, " "), err, output)
	}
	return out
}

func build(t *testing.T, pkg string) string {
	t.Helper()
	return buildVariant(t, pkg, "", "default")
}

func buildDev(t *testing.T, pkg string) string {
	t.Helper()
	return buildVariant(t, pkg, "ambi_dev", "dev")
}

func buildMetrics(t *testing.T, pkg string) string {
	t.Helper()
	return buildVariant(t, pkg, "ambi_metrics", "metrics")
}

func launch(t *testing.T, bin string) *appProc {
	t.Helper()

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdin pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatalf("create stdout pipe: %v", err)
	}

	stderr := &syncBuffer{}
	cmd := exec.Command(bin)
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio")

	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		t.Fatalf("start %s: %v", bin, err)
	}
	_ = inR.Close()
	_ = outW.Close()

	proc := &appProc{
		cmd:     cmd,
		client:  agent.NewClient(outR, inW),
		stdinW:  inW,
		stdoutR: outR,
		stderr:  stderr,
		done:    make(chan struct{}),
	}
	go func() {
		proc.exitErr = cmd.Wait()
		close(proc.done)
	}()

	t.Cleanup(func() {
		_ = proc.client.Close()
		_ = proc.stdinW.Close()
		_ = proc.stdoutR.Close()
		select {
		case <-proc.done:
		case <-time.After(5 * time.Second):
			_ = proc.cmd.Process.Kill()
			<-proc.done
		}
		if t.Failed() {
			if s := strings.TrimSpace(proc.stderr.String()); s != "" {
				t.Logf("child stderr:\n%s", s)
			}
		}
	})
	return proc
}

func hello(t *testing.T, proc *appProc) agent.HelloResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res, err := proc.client.HelloContext(ctx, agent.HelloParams{
		Client:       "ambi-e2e",
		Capabilities: []string{agent.CapRead, agent.CapMutate},
	})
	if err != nil {
		t.Fatalf("agent hello: %v\nstderr:\n%s", err, proc.stderr.String())
	}
	return res
}

func observe(t *testing.T, proc *appProc) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last agent.ObserveResult
	var lastWaitRev uint64
	var lastErr error
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			t.Fatalf("observe timed out waiting for presented idle frame (lastErr=%v frame=%d rev=%d waitRev=%d busy=%v)\nstderr:\n%s",
				lastErr, last.Frame, last.Rev, lastWaitRev, last.Busy, proc.stderr.String())
		}
		waitMS := max(int(rem/time.Millisecond), 1)
		waitCtx, cancelWait := context.WithDeadline(t.Context(), deadline)
		w, err := proc.client.WaitContext(waitCtx, agent.WaitParams{Idle: true, TimeoutMS: waitMS})
		cancelWait()
		if err != nil {
			if agent.ErrorCode(err) == agent.ErrNotFound {
				lastErr = err
				time.Sleep(10 * time.Millisecond)
				continue
			}
			t.Fatalf("agent wait idle: %v\nstderr:\n%s", err, proc.stderr.String())
		}
		lastWaitRev = w.Rev

		obsCtx, cancelObs := context.WithDeadline(t.Context(), deadline)
		obs, err := proc.client.ObserveContext(obsCtx, agent.ObserveParams{})
		cancelObs()
		if err != nil {
			if agent.ErrorCode(err) == agent.ErrNotFound {
				lastErr = err
				time.Sleep(10 * time.Millisecond)
				continue
			}
			t.Fatalf("agent observe: %v\nstderr:\n%s", err, proc.stderr.String())
		}
		last = obs
		lastErr = nil
		if obs.Frame > 0 && obs.Rev == w.Rev && !obs.Busy {
			return obs
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMergeGoTags(t *testing.T) {
	cases := []struct {
		name      string
		inherited string
		variant   string
		want      string
	}{
		{
			name:      "empty_default",
			inherited: "",
			variant:   "",
			want:      "",
		},
		{
			name:      "metrics_dropped_for_default",
			inherited: "ambi_metrics",
			variant:   "",
			want:      "",
		},
		{
			name:      "metal_native_kept_dev_dropped_for_default",
			inherited: "ambi_dev,ambi_metal_native",
			variant:   "",
			want:      "ambi_metal_native",
		},
		{
			name:      "d3d11_native_kept_metrics_dropped_for_dev",
			inherited: "ambi_d3d11_native,ambi_metrics",
			variant:   "ambi_dev",
			want:      "ambi_d3d11_native,ambi_dev",
		},
		{
			name:      "duplicate_metal_native_deduped_for_metrics",
			inherited: "ambi_metal_native ambi_metal_native",
			variant:   "ambi_metrics",
			want:      "ambi_metal_native,ambi_metrics",
		},
		{
			name:      "variant_matching_inherited_deduped",
			inherited: "ambi_metal_native,ambi_wayland_test,ambigpu",
			variant:   "ambi_metal_native",
			want:      "ambi_metal_native",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeGoTags(tc.inherited, tc.variant); got != tc.want {
				t.Fatalf("mergeGoTags(%q, %q) = %q, want %q", tc.inherited, tc.variant, got, tc.want)
			}
		})
	}
}

type captureFatalTB struct {
	*testing.T
	failed bool
	msg    string
}

func (c *captureFatalTB) Fatalf(format string, args ...any) {
	c.failed = true
	c.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestBuildVariantPrebuiltLookup(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("AMBI_E2E_BIN", binDir)

	otherPkg := "examples/other"
	wantDefault := filepath.Join(binDir, prebuiltBinaryName(otherPkg, "default"))
	wantDev := filepath.Join(binDir, prebuiltBinaryName(otherPkg, "dev"))
	wantMetrics := filepath.Join(binDir, prebuiltBinaryName(otherPkg, "metrics"))
	if err := os.WriteFile(wantDefault, []byte("default-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantDev, []byte("dev-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wantMetrics, []byte("metrics-bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	if got := build(t, otherPkg); got != wantDefault {
		t.Fatalf("build(%q) = %q, want %q", otherPkg, got, wantDefault)
	}
	if got := buildDev(t, otherPkg); got != wantDev {
		t.Fatalf("buildDev(%q) = %q, want %q", otherPkg, got, wantDev)
	}
	if got := buildMetrics(t, otherPkg); got != wantMetrics {
		t.Fatalf("buildMetrics(%q) = %q, want %q", otherPkg, got, wantMetrics)
	}

	missingPkg := "examples/missing"
	for _, tc := range []struct {
		name    string
		tag     string
		variant string
	}{
		{name: "missing_default", tag: "", variant: "default"},
		{name: "missing_dev", tag: "ambi_dev", variant: "dev"},
		{name: "missing_metrics", tag: "ambi_metrics", variant: "metrics"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &captureFatalTB{T: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				buildVariant(fake, missingPkg, tc.tag, tc.variant)
			}()
			<-done
			if !fake.failed || !strings.Contains(fake.msg, "prebuilt e2e binary missing:") {
				t.Fatalf("missing %s failed=%v msg=%q, want fatal missing error", tc.variant, fake.failed, fake.msg)
			}
		})
	}
}

func TestBuildExplicitTagsOverridesGOFLAGS(t *testing.T) {
	helloPkg := "examples/hello"
	wantEmptyArgs := []string{"build", "-tags", "", "-o", "/tmp/out", "./" + helloPkg}
	if got := buildGoArgs("ambi_dev,ambi_metrics", "", "/tmp/out", helloPkg); !slices.Equal(got, wantEmptyArgs) {
		t.Fatalf("buildGoArgs default = %q, want %q", got, wantEmptyArgs)
	}
	wantDevArgs := []string{"build", "-tags", "ambi_metal_native,ambi_dev", "-o", "/tmp/out", "./" + helloPkg}
	if got := buildGoArgs("ambi_metal_native,ambi_metrics", "ambi_dev", "/tmp/out", helloPkg); !slices.Equal(got, wantDevArgs) {
		t.Fatalf("buildGoArgs dev = %q, want %q", got, wantDevArgs)
	}

	if _, err := exec.LookPath("go"); err != nil {
		return
	}
	t.Setenv("AMBI_E2E_BIN", "")
	t.Setenv("GOFLAGS", "-tags=ambi_dev")
	bin := build(t, helloPkg)
	nmOut, err := exec.Command("go", "tool", "nm", bin).CombinedOutput()
	if err != nil {
		t.Fatalf("go tool nm %s: %v\n%s", bin, err, nmOut)
	}
	if strings.Contains(string(nmOut), "internal/agentserver.") {
		t.Fatalf("default build leaked ambi_dev agentserver symbols despite explicit -tags \"\" under GOFLAGS=-tags=ambi_dev")
	}
}
