package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

func TestPinsMatchFetchWrappersAndLoaders(t *testing.T) {
	for _, script := range []string{
		"../../scripts/fetch-wgpu.sh",
		"../../scripts/fetch-accesskit.sh",
		"../../scripts/fetch-webview2.sh",
	} {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "go run ./cmd/ambi-dependencies install") {
			t.Errorf("%s is not a thin wrapper around cmd/ambi-dependencies", script)
		}
	}

	pkg, ok := nativedeps.Lookup(nativedeps.ComponentWGPU, "darwin/arm64")
	if !ok {
		t.Fatal("missing wgpu darwin/arm64 in nativedeps")
	}
	loader, err := os.ReadFile("../../internal/gpu/wgpunative/loader.go")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^const pinnedVersion uint32 = (0x[0-9a-f]+)\r?$`).FindSubmatch(loader)
	if len(pin) != 2 {
		t.Fatal("wgpu-native loader version pin not found")
	}
	abi, err := strconv.ParseUint(string(pin[1]), 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	version := fmt.Sprintf("v%d.%d.%d.%d", byte(abi>>24), byte(abi>>16), byte(abi>>8), byte(abi))
	if version != pkg.Version {
		t.Errorf("loader pins %s, nativedeps has %s", version, pkg.Version)
	}
}

func TestBundleRejectsWrongWGPU(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "libwgpu_native.so")
	data := []byte("wrong wgpu library")
	if err := os.WriteFile(lib, data, 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, _ := nativedeps.Lookup(nativedeps.ComponentWGPU, "linux/amd64")
	s := spec{
		Target:           "linux/amd64",
		Exe:              "demo",
		Version:          "1.0.0",
		WGPU:             lib,
		WithoutAccessKit: true,
		Out:              filepath.Join(dir, "dist"),
	}
	_, err := run(s, ".", "")
	for _, want := range []string{pkg.Version, fmt.Sprintf("%q", lib), pkg.PrimarySHA256, fmt.Sprintf("%x", sha256.Sum256(data)), "cmd/ambi-dependencies install -target linux-amd64 -components wgpu"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("run returned %v, want error containing %q", err, want)
		}
	}
	if _, err := os.Stat(s.Out); !os.IsNotExist(err) {
		t.Fatalf("output directory after digest mismatch: %v", err)
	}
}

func TestBundleRejectsWrongAccessKitAndWebView2(t *testing.T) {
	for _, tc := range []struct {
		target string
		id     string
	}{
		{"darwin/arm64", "com.example.demo"},
		{"linux/amd64", ""},
		{"windows/amd64", ""},
	} {
		t.Run("accesskit/"+tc.target, func(t *testing.T) {
			srcDir := t.TempDir()
			stageDir := t.TempDir()
			ak := filepath.Join(srcDir, "accesskit-bad")
			if err := os.WriteFile(ak, []byte("wrong accesskit"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentAccessKit, tc.target, ak, stageDir); err == nil ||
				!strings.Contains(err.Error(), "SHA-256 mismatch") ||
				!strings.Contains(err.Error(), "cmd/ambi-dependencies install") {
				t.Fatalf("%s: expected SHA-256 mismatch error, got %v", tc.target, err)
			}
		})
	}
	t.Run("webview2/windows/amd64", func(t *testing.T) {
		srcDir := t.TempDir()
		stageDir := t.TempDir()
		wv := filepath.Join(srcDir, "WebView2Loader.dll")
		if err := os.WriteFile(wv, []byte("wrong webview2"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := stagePinnedBundleComponent(nativedeps.ComponentWebView2, "windows/amd64", wv, stageDir); err == nil ||
			!strings.Contains(err.Error(), "SHA-256 mismatch") ||
			!strings.Contains(err.Error(), "cmd/ambi-dependencies install") {
			t.Fatalf("webview2: expected SHA-256 mismatch error, got %v", err)
		}
	})
}

func TestWGPUBundlePolicyMatrix(t *testing.T) {
	t.Run("normalize_and_default_policy", func(t *testing.T) {
		for _, tc := range []struct {
			in      string
			norm    string
			wantOK  bool
			wantPol wgpuBundlePolicy
		}{
			{"darwin/arm64", "darwin/arm64", true, wgpuBundleByDefault},
			{" darwin-arm64 ", "darwin/arm64", true, wgpuBundleByDefault},
			{"linux/amd64", "linux/amd64", true, wgpuBundleByDefault},
			{"linux-arm64", "linux/arm64", true, wgpuBundleByDefault},
			{"windows/amd64", "windows/amd64", true, wgpuBundleByDefault},
			{"windows/arm64", "", false, wgpuUnsupported},
			{"plan9/amd64", "", false, wgpuUnsupported},
			{"", "", false, wgpuUnsupported},
		} {
			gotNorm, gotOK := normalizeBundleTarget(tc.in)
			if gotNorm != tc.norm || gotOK != tc.wantOK {
				t.Errorf("normalizeBundleTarget(%q) = (%q, %v), want (%q, %v)", tc.in, gotNorm, gotOK, tc.norm, tc.wantOK)
			}
			if gotPol := defaultWGPUBundlePolicy(tc.in); gotPol != tc.wantPol {
				t.Errorf("defaultWGPUBundlePolicy(%q) = %v, want %v", tc.in, gotPol, tc.wantPol)
			}
		}
	})

	t.Run("bundle_by_default_branches", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		tpDir := filepath.Join(dir, "third_party", "wgpu", "darwin-arm64")
		if err := os.MkdirAll(tpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tpLib := filepath.Join(tpDir, "libwgpu_native.dylib")
		if err := os.WriteFile(tpLib, []byte("tp"), 0o644); err != nil {
			t.Fatal(err)
		}
		envLib := filepath.Join(t.TempDir(), "libwgpu_native.dylib")
		if err := os.WriteFile(envLib, []byte("env"), 0o644); err != nil {
			t.Fatal(err)
		}
		explicitLib := filepath.Join(t.TempDir(), "custom.dylib")
		if err := os.WriteFile(explicitLib, []byte("explicit"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Conflict between -without-wgpu and -wgpu (including "auto").
		for _, wgpuVal := range []string{explicitLib, "auto"} {
			s := spec{Target: "darwin/arm64", WithoutWGPU: true, WGPU: wgpuVal}
			if err := applyWGPUPolicy(&s); err == nil || !strings.Contains(err.Error(), "-without-wgpu conflicts with -wgpu") {
				t.Fatalf("conflict with %q: got %v", wgpuVal, err)
			}
		}

		// Empty and "auto" resolve via AMBI_WGPU_LIB, then third_party, with no build tags.
		t.Setenv("AMBI_WGPU_LIB", envLib)
		for _, val := range []string{"", "auto"} {
			s := spec{Target: "darwin/arm64", WGPU: val}
			if err := applyWGPUPolicy(&s); err != nil || s.WGPU != envLib || len(s.buildTags) != 0 || !s.includeWGPU() {
				t.Fatalf("val=%q: got (WGPU=%q, tags=%v, err=%v)", val, s.WGPU, s.buildTags, err)
			}
		}
		t.Setenv("AMBI_WGPU_LIB", "")
		sTP := spec{Target: "darwin/arm64", WGPU: "auto"}
		if err := applyWGPUPolicy(&sTP); err != nil || sTP.WGPU != tpLib || len(sTP.buildTags) != 0 {
			t.Fatalf("auto third_party: got (WGPU=%q, tags=%v, err=%v)", sTP.WGPU, sTP.buildTags, err)
		}

		// Mismatched AMBI_WGPU_LIB basename falls back to third_party/wgpu.
		mismatchEnv := filepath.Join(t.TempDir(), "libwgpu_native.so")
		if err := os.WriteFile(mismatchEnv, []byte("wrong-os"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AMBI_WGPU_LIB", mismatchEnv)
		sMismatch := spec{Target: "darwin/arm64", WGPU: "auto"}
		if err := applyWGPUPolicy(&sMismatch); err != nil || sMismatch.WGPU != tpLib || len(sMismatch.buildTags) != 0 {
			t.Fatalf("mismatched env fallback: got (WGPU=%q, tags=%v, err=%v), want %q", sMismatch.WGPU, sMismatch.buildTags, err, tpLib)
		}
		t.Setenv("AMBI_WGPU_LIB", "")

		// Explicit path skips env/third_party.
		sExp := spec{Target: "darwin/arm64", WGPU: explicitLib}
		if err := applyWGPUPolicy(&sExp); err != nil || sExp.WGPU != explicitLib || len(sExp.buildTags) != 0 {
			t.Fatalf("explicit: got (WGPU=%q, tags=%v, err=%v)", sExp.WGPU, sExp.buildTags, err)
		}

		// Missing explicit path returns stat error.
		sMissPath := spec{Target: "darwin/arm64", WGPU: filepath.Join(t.TempDir(), "missing.dylib")}
		if err := applyWGPUPolicy(&sMissPath); !os.IsNotExist(err) {
			t.Fatalf("missing path: got %v, want IsNotExist", err)
		}

		// -without-wgpu ignores AMBI_WGPU_LIB and third_party, and injects native tag per target.
		t.Setenv("AMBI_WGPU_LIB", envLib)
		for _, tc := range []struct {
			target  string
			wantTag string
		}{
			{"darwin/arm64", "ambi_metal_native"},
			{"linux/amd64", "ambi_vulkan_native"},
			{"linux/arm64", "ambi_vulkan_native"},
			{"windows/amd64", "ambi_d3d11_native"},
		} {
			s := spec{Target: tc.target, WithoutWGPU: true, buildTags: []string{"stale"}}
			if err := applyWGPUPolicy(&s); err != nil {
				t.Fatalf("%s -without-wgpu failed: %v", tc.target, err)
			}
			if s.WGPU != "" || s.includeWGPU() || !slices.Equal(s.buildTags, []string{tc.wantTag}) {
				t.Fatalf("%s -without-wgpu = (WGPU=%q, tags=%v), want (\"\", [%s])", tc.target, s.WGPU, s.buildTags, tc.wantTag)
			}
		}

		// Missing wgpu when bundling by default reports CLI hint.
		emptyDir := t.TempDir()
		t.Chdir(emptyDir)
		t.Setenv("AMBI_WGPU_LIB", "")
		sNotFound := spec{Target: "linux/amd64"}
		if err := applyWGPUPolicy(&sNotFound); err == nil || !strings.Contains(err.Error(), "libwgpu_native.so not found") {
			t.Fatalf("missing default wgpu: got %v", err)
		}
	})

	t.Run("omit_by_default_branches", func(t *testing.T) {
		orig := wgpuBundlePolicyForTarget
		wgpuBundlePolicyForTarget = func(string) wgpuBundlePolicy { return wgpuOmitByDefault }
		t.Cleanup(func() { wgpuBundlePolicyForTarget = orig })

		dir := t.TempDir()
		t.Chdir(dir)
		tpDir := filepath.Join(dir, "third_party", "wgpu", "linux-amd64")
		if err := os.MkdirAll(tpDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tpLib := filepath.Join(tpDir, "libwgpu_native.so")
		if err := os.WriteFile(tpLib, []byte("tp"), 0o644); err != nil {
			t.Fatal(err)
		}
		envLib := filepath.Join(t.TempDir(), "libwgpu_native.so")
		if err := os.WriteFile(envLib, []byte("env"), 0o644); err != nil {
			t.Fatal(err)
		}
		explicitLib := filepath.Join(t.TempDir(), "custom.so")
		if err := os.WriteFile(explicitLib, []byte("explicit"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Default omits wgpu, ignores AMBI_WGPU_LIB and third_party, and injects no tag.
		t.Setenv("AMBI_WGPU_LIB", envLib)
		for _, without := range []bool{false, true} {
			s := spec{Target: "linux/amd64", WithoutWGPU: without, buildTags: []string{"stale"}}
			if err := applyWGPUPolicy(&s); err != nil {
				t.Fatalf("without=%v: %v", without, err)
			}
			if s.WGPU != "" || s.includeWGPU() || len(s.buildTags) != 0 {
				t.Fatalf("without=%v: got (WGPU=%q, tags=%v), want (\"\", nil)", without, s.WGPU, s.buildTags)
			}
		}

		// Explicit -wgpu=auto and -wgpu=<path> bundle wgpu and inject ambi_wgpu_legacy.
		sAuto := spec{Target: "linux/amd64", WGPU: "auto"}
		if err := applyWGPUPolicy(&sAuto); err != nil || sAuto.WGPU != envLib || !slices.Equal(sAuto.buildTags, []string{wgpuLegacyBuildTag}) {
			t.Fatalf("auto env: got (WGPU=%q, tags=%v, err=%v)", sAuto.WGPU, sAuto.buildTags, err)
		}
		t.Setenv("AMBI_WGPU_LIB", "")
		sAutoTP := spec{Target: "linux/amd64", WGPU: "auto"}
		if err := applyWGPUPolicy(&sAutoTP); err != nil || sAutoTP.WGPU != tpLib || !slices.Equal(sAutoTP.buildTags, []string{wgpuLegacyBuildTag}) {
			t.Fatalf("auto tp: got (WGPU=%q, tags=%v, err=%v)", sAutoTP.WGPU, sAutoTP.buildTags, err)
		}
		sExp := spec{Target: "linux/amd64", WGPU: explicitLib}
		if err := applyWGPUPolicy(&sExp); err != nil || sExp.WGPU != explicitLib || !slices.Equal(sExp.buildTags, []string{wgpuLegacyBuildTag}) {
			t.Fatalf("explicit: got (WGPU=%q, tags=%v, err=%v)", sExp.WGPU, sExp.buildTags, err)
		}

		// Missing -wgpu=auto fails closed.
		t.Chdir(t.TempDir())
		sMiss := spec{Target: "linux/amd64", WGPU: "auto"}
		if err := applyWGPUPolicy(&sMiss); err == nil || !strings.Contains(err.Error(), "libwgpu_native.so not found") {
			t.Fatalf("missing auto: got %v", err)
		}

		// Conflict fails closed.
		sConflict := spec{Target: "linux/amd64", WithoutWGPU: true, WGPU: "auto"}
		if err := applyWGPUPolicy(&sConflict); err == nil || !strings.Contains(err.Error(), "conflicts with -wgpu") {
			t.Fatalf("conflict: got %v", err)
		}
	})

	t.Run("unsupported_and_unpinned_and_tags_arg", func(t *testing.T) {
		orig := wgpuBundlePolicyForTarget
		wgpuBundlePolicyForTarget = func(string) wgpuBundlePolicy { return wgpuUnsupported }
		t.Cleanup(func() { wgpuBundlePolicyForTarget = orig })

		sDef := spec{Target: "windows/arm64"}
		if err := applyWGPUPolicy(&sDef); err != nil || !sDef.WithoutWGPU || sDef.includeWGPU() {
			t.Fatalf("unsupported default: got (WithoutWGPU=%v, err=%v)", sDef.WithoutWGPU, err)
		}
		sExp := spec{Target: "windows/arm64", WGPU: "wgpu_native.dll"}
		if err := applyWGPUPolicy(&sExp); err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("unsupported explicit: got %v", err)
		}
		if _, err := wgpuSource("windows/arm64", "wgpu_native.dll"); err == nil || !strings.Contains(err.Error(), "not pinned") {
			t.Fatalf("unpinned wgpuSource: got %v", err)
		}
		if got := appendBuildTagsArg([]string{"build"}, nil); !slices.Equal(got, []string{"build"}) {
			t.Fatalf("empty tags mutated args: %v", got)
		}
		if got := appendBuildTagsArg([]string{"build"}, []string{"a", "b"}); !slices.Equal(got, []string{"build", "-tags", "a,b"}) {
			t.Fatalf("non-empty tags: %v", got)
		}
	})
}

func writeZeroWGPUFixtureRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("needs the host Go toolchain")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")

	depDir := filepath.Join(dir, "extdep")
	if err := os.MkdirAll(depDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles := map[string]string{
		"go.mod": "module github.com/linuxsong/ambi\n\ngo 1.22\n\nrequire example.com/extdep v0.0.0\n\nreplace example.com/extdep => ./extdep\n",
		"main.go": `package main
func main() { println(backendName) }
`,
		"backend_default.go": `//go:build !ambi_metal_native && !ambi_d3d11_native && !ambi_vulkan_native && !ambi_wgpu_legacy
package main
const backendName = "default"
`,
		"backend_metal.go": `//go:build ambi_metal_native
package main
import _ "example.com/extdep"
const backendName = "metal"
`,
		"backend_d3d11.go": `//go:build ambi_d3d11_native
package main
import _ "example.com/extdep"
const backendName = "d3d11"
`,
		"backend_vulkan.go": `//go:build ambi_vulkan_native
package main
import _ "example.com/extdep"
const backendName = "vulkan"
`,
		"backend_legacy.go": `//go:build ambi_wgpu_legacy
package main
import _ "example.com/extdep"
const backendName = "legacy"
`,
		"extdep/go.mod":  "module example.com/extdep\n\ngo 1.22\n",
		"extdep/dep.go":  "package extdep\n",
		"extdep/LICENSE": "extdep tag-gated license fixture\n",
		"LICENSE":        "ambi license fixture",
		"THIRD_PARTY_NOTICES.md": "# Third-party notices\n\n" +
			"## Taffy\n\ntaffy fixture\n\n" +
			"## wgpu-native\n\nwgpu overview fixture\n\n### Static Dependencies & Runtime Toolchain Audit\n\nGCC-exception-3.1 pp-rs fixture\n\n" +
			"## AccessKit\n\naccesskit overview fixture\n\n" +
			"## Test-only material\n\ntest-only fixture\n",
		"LICENSE.MIT":      "MIT fixture",
		"LICENSE.APACHE":   "Apache fixture",
		"LICENSE-MIT":      "AccessKit MIT fixture",
		"LICENSE-APACHE":   "AccessKit Apache fixture",
		"LICENSE.chromium": "AccessKit Chromium fixture",
	}
	for rel, content := range writeFiles {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func assertNoWGPUNotices(t *testing.T, label string, notices []byte) {
	t.Helper()
	if !bytes.Contains(notices, []byte("## Taffy")) {
		t.Errorf("%s notices missing ## Taffy:\n%s", label, notices)
	}
	forbidden := []string{
		"## wgpu-native",
		"wgpu overview fixture",
		"Static Dependencies",
		"wgpu-native — LICENSE.MIT",
		"wgpu-native — LICENSE.APACHE",
		"GCC-exception-3.1",
		"ZPL-2.1",
		"winpthreads",
	}
	for _, f := range forbidden {
		if bytes.Contains(notices, []byte(f)) {
			t.Errorf("%s notices unexpectedly contain %q:\n%s", label, f, notices)
		}
	}
}

func TestBundleZeroWGPUEndToEndAndTagConsistency(t *testing.T) {
	t.Run("macos_without_wgpu_and_omit_legacy", func(t *testing.T) {
		dir := writeZeroWGPUFixtureRepo(t)
		t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "should-not-read.dylib"))
		s := spec{
			Target:      "darwin/arm64",
			Exe:         "demo",
			Name:        "ZeroWGPU",
			ID:          "com.example.zerowgpu",
			Version:     "1.0.0",
			WithoutWGPU: true,
			MinMacOS:    "11.0",
			Out:         t.TempDir(),
		}
		if runtime.GOOS == "darwin" {
			s.Sign = "-"
		}
		out, err := run(s, ".", "-s -w")
		if err != nil {
			t.Fatalf("run(-without-wgpu) darwin failed: %v", err)
		}
		app := out[0]
		if _, err := os.Stat(filepath.Join(app, "Contents", "Frameworks")); !os.IsNotExist(err) {
			t.Fatalf("Contents/Frameworks should not exist when both wgpu and AccessKit are omitted: %v", err)
		}
		notices, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		assertNoWGPUNotices(t, "macOS", notices)
		if !bytes.Contains(notices, []byte("extdep tag-gated license fixture")) {
			t.Fatalf("moduleRoots missed build-tag-gated extdep license:\n%s", notices)
		}
		if runtime.GOOS == "darwin" {
			verify := exec.Command("codesign", codesignVerifyArgs(app)...)
			if vOut, vErr := verify.CombinedOutput(); vErr != nil {
				t.Fatalf("codesign --verify failed: %v\n%s", vErr, vOut)
			}
		}

		// Under wgpuOmitByDefault, explicit -wgpu=auto resolves library and injects ambi_wgpu_legacy.
		orig := wgpuBundlePolicyForTarget
		wgpuBundlePolicyForTarget = func(target string) wgpuBundlePolicy {
			if target == "darwin/arm64" {
				return wgpuOmitByDefault
			}
			return orig(target)
		}
		t.Cleanup(func() { wgpuBundlePolicyForTarget = orig })

		fakeLib := filepath.Join(dir, "libwgpu_native.dylib")
		if err := os.WriteFile(fakeLib, []byte("fake dylib"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AMBI_WGPU_LIB", fakeLib)
		sLegacy := s
		sLegacy.WithoutWGPU = false
		sLegacy.WGPU = "auto"
		sLegacy.Sign = ""
		sLegacy.Out = t.TempDir()
		if err := sLegacy.complete(); err != nil {
			t.Fatalf("legacy complete failed: %v", err)
		}
		if !slices.Equal(sLegacy.buildTags, []string{wgpuLegacyBuildTag}) {
			t.Fatalf("legacy tags = %v, want [%s]", sLegacy.buildTags, wgpuLegacyBuildTag)
		}
		legacyOut, err := buildBundle(sLegacy, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("legacy buildBundle failed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(legacyOut[0], "Contents", "Frameworks", "libwgpu_native.dylib")); err != nil {
			t.Fatalf("legacy .app missing libwgpu_native.dylib: %v", err)
		}
		legacyNotices, err := os.ReadFile(filepath.Join(legacyOut[0], "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(legacyNotices, []byte("extdep tag-gated license fixture")) || !bytes.Contains(legacyNotices, []byte("wgpu-native — LICENSE.MIT")) {
			t.Fatalf("legacy notices missing expected sections:\n%s", legacyNotices)
		}

		// Without wgpu but WITH explicit AccessKit: Frameworks/ exists with signed libaccesskit.dylib and no libwgpu_native.dylib.
		akLib := filepath.Join(dir, "libaccesskit.dylib")
		if err := copyFile(akLib, os.Args[0], 0o755); err != nil {
			t.Fatal(err)
		}
		sAK := s
		sAK.AccessKit = akLib
		sAK.accessKitDir = dir
		sAK.Out = t.TempDir()
		if err := sAK.complete(); err != nil {
			t.Fatalf("macOS accesskit-only complete failed: %v", err)
		}
		akOut, err := buildBundle(sAK, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("macOS accesskit-only buildBundle failed: %v", err)
		}
		akApp := akOut[0]
		if _, err := os.Stat(filepath.Join(akApp, "Contents", "Frameworks", "libaccesskit.dylib")); err != nil {
			t.Fatalf("macOS accesskit-only missing libaccesskit.dylib: %v", err)
		}
		if _, err := os.Stat(filepath.Join(akApp, "Contents", "Frameworks", "libwgpu_native.dylib")); !os.IsNotExist(err) {
			t.Fatalf("macOS accesskit-only unexpectedly bundled libwgpu_native.dylib: %v", err)
		}
		akNotices, err := os.ReadFile(filepath.Join(akApp, "Contents", "Resources", "THIRD-PARTY-NOTICES.txt"))
		if err != nil {
			t.Fatal(err)
		}
		assertNoWGPUNotices(t, "macOS accesskit-only", akNotices)
		if !bytes.Contains(akNotices, []byte("AccessKit — LICENSE-MIT")) {
			t.Fatalf("macOS accesskit-only notices missing AccessKit — LICENSE-MIT:\n%s", akNotices)
		}
		if runtime.GOOS == "darwin" {
			verify := exec.Command("codesign", codesignVerifyArgs(akApp)...)
			if vOut, vErr := verify.CombinedOutput(); vErr != nil {
				t.Fatalf("macOS accesskit-only codesign --verify failed: %v\n%s", vErr, vOut)
			}
		}
	})

	t.Run("windows_without_wgpu_and_omit_legacy", func(t *testing.T) {
		dir := writeZeroWGPUFixtureRepo(t)
		t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "should-not-read.dll"))
		s := spec{
			Target:           "windows/amd64",
			Exe:              "demo",
			Name:             "ZeroWGPU",
			Version:          "1.0.0",
			WithoutWGPU:      true,
			WithoutAccessKit: true,
			WithoutWebView2:  true,
			Out:              t.TempDir(),
		}
		if err := s.complete(); err != nil {
			t.Fatalf("windows complete(-without-wgpu) failed: %v", err)
		}
		out, err := buildBundle(s, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows buildBundle(-without-wgpu) failed: %v", err)
		}
		readZip := func(p string) map[string][]byte {
			t.Helper()
			z, err := zip.OpenReader(p)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			files := make(map[string][]byte)
			for _, f := range z.File {
				rc, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				files[f.Name], err = io.ReadAll(rc)
				rc.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			return files
		}
		files := readZip(out[0])
		if _, ok := files["demo/wgpu_native.dll"]; ok {
			t.Fatalf("windows zip unexpectedly contains wgpu_native.dll")
		}
		assertNoWGPUNotices(t, "Windows", files["demo/THIRD-PARTY-NOTICES.txt"])
		for _, forbidden := range []string{"wgpu_native.dll", "accesskit.dll", "AccessKit — LICENSE-MIT", "Zope Public License (ZPL) Version 2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:"} {
			if bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte(forbidden)) {
				t.Errorf("windows dual-zero notices unexpectedly contain %q:\n%s", forbidden, files["demo/THIRD-PARTY-NOTICES.txt"])
			}
		}
		if !bytes.Contains(files["demo/THIRD-PARTY-NOTICES.txt"], []byte("extdep tag-gated license fixture")) {
			t.Fatalf("windows moduleRoots missed build-tag-gated extdep license:\n%s", files["demo/THIRD-PARTY-NOTICES.txt"])
		}

		// Without wgpu but WITH AccessKit: keeps accesskit.dll and emits AccessKit MinGW/GCC-exception-3.1 notice
		// with zero wgpu-native / wgpu_native.dll / winpthreads / pp-rs remnants.
		akDLL := filepath.Join(dir, "accesskit.dll")
		if err := os.WriteFile(akDLL, []byte("fake accesskit dll"), 0o644); err != nil {
			t.Fatal(err)
		}
		sAK := s
		sAK.WithoutAccessKit = false
		sAK.AccessKit = akDLL
		sAK.accessKitDir = dir
		sAK.Out = t.TempDir()
		if err := sAK.complete(); err != nil {
			t.Fatalf("windows accesskit-only complete failed: %v", err)
		}
		akOut, err := buildBundle(sAK, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows accesskit-only buildBundle failed: %v", err)
		}
		akFiles := readZip(akOut[0])
		if _, ok := akFiles["demo/wgpu_native.dll"]; ok {
			t.Fatalf("windows accesskit-only zip unexpectedly contains wgpu_native.dll")
		}
		if _, ok := akFiles["demo/accesskit.dll"]; !ok {
			t.Fatalf("windows accesskit-only zip missing accesskit.dll")
		}
		akNotices := akFiles["demo/THIRD-PARTY-NOTICES.txt"]
		for _, want := range []string{"accesskit.dll", "GCC-exception-3.1", "MinGW-w64", "ZPL-2.1", "Zope Public License (ZPL) Version 2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:", "AccessKit — LICENSE-MIT"} {
			if !bytes.Contains(akNotices, []byte(want)) {
				t.Errorf("windows accesskit-only notices missing %q:\n%s", want, akNotices)
			}
		}
		for _, forbidden := range []string{"## wgpu-native", "wgpu_native.dll", "wgpu-native — LICENSE.MIT", "winpthreads", "pp-rs"} {
			if bytes.Contains(akNotices, []byte(forbidden)) {
				t.Errorf("windows accesskit-only notices unexpectedly contain %q:\n%s", forbidden, akNotices)
			}
		}

		// With explicit wgpu under wgpuOmitByDefault (and AccessKit containing GCC-exception-3.1),
		// BOTH windowsToolchainNotice and accesskit.dll attribution must be present without cross-masking.
		orig := wgpuBundlePolicyForTarget
		wgpuBundlePolicyForTarget = func(target string) wgpuBundlePolicy {
			if target == "windows/amd64" {
				return wgpuOmitByDefault
			}
			return orig(target)
		}
		t.Cleanup(func() { wgpuBundlePolicyForTarget = orig })
		fakeDLL := filepath.Join(dir, "wgpu_native.dll")
		if err := os.WriteFile(fakeDLL, []byte("fake dll"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Keep ## AccessKit with accesskit.dll + GCC-exception-3.1 while dropping ## wgpu-native
		// to verify hasWindowsToolchainNotice scopes checks per section and still appends windowsToolchainNotice.
		if err := os.WriteFile("THIRD_PARTY_NOTICES.md", []byte(
			"# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## AccessKit\n\naccesskit.dll GPL-3.0-or-later WITH GCC-exception-3.1 MinGW-w64 ZPL-2.1\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		sLegacy := sAK
		sLegacy.WithoutWGPU = false
		sLegacy.WGPU = fakeDLL
		sLegacy.Out = t.TempDir()
		if err := sLegacy.complete(); err != nil {
			t.Fatalf("windows legacy complete failed: %v", err)
		}
		legacyOut, err := buildBundle(sLegacy, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows legacy buildBundle failed: %v", err)
		}
		legacyFiles := readZip(legacyOut[0])
		if _, ok := legacyFiles["demo/wgpu_native.dll"]; !ok {
			t.Fatalf("windows legacy zip missing wgpu_native.dll")
		}
		for _, want := range []string{"wgpu_native.dll", "winpthreads", "accesskit.dll", "GCC-exception-3.1", "Zope Public License (ZPL) Version 2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:"} {
			if !bytes.Contains(legacyFiles["demo/THIRD-PARTY-NOTICES.txt"], []byte(want)) {
				t.Fatalf("windows legacy notices missing %q:\n%s", want, legacyFiles["demo/THIRD-PARTY-NOTICES.txt"])
			}
		}

		// Incomplete ## AccessKit (has accesskit.dll + GCC-exception-3.1 but lacks ZPL-2.1 text/copyright)
		// must NOT suppress windowsAccessKitToolchainNotice fallback.
		sIncomplete := sAK
		sIncomplete.WithoutWGPU = true
		sIncomplete.WGPU = ""
		sIncomplete.Out = t.TempDir()
		incOut, err := buildBundle(sIncomplete, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows incomplete accesskit buildBundle failed: %v", err)
		}
		incNotices := readZip(incOut[0])["demo/THIRD-PARTY-NOTICES.txt"]
		for _, want := range []string{
			"Zope Public License (ZPL) Version 2.1",
			"Copyright (c) 2009 - 2013 by the mingw-w64 project",
			"1. Redistributions in source code",
			"5. If any files are modified",
			"Disclaimer:",
		} {
			if !bytes.Contains(incNotices, []byte(want)) {
				t.Fatalf("windows incomplete accesskit notices missing %q:\n%s", want, incNotices)
			}
		}

		// Symmetric tail-section guard: when ## AccessKit is the trailing section and mentions
		// accesskit.dll WITHOUT GCC-exception-3.1, appending windowsToolchainNotice must NOT
		// pollute the trailing section or mask the missing windowsAccessKitToolchainNotice.
		if err := os.WriteFile("THIRD_PARTY_NOTICES.md", []byte(
			"# Third-party notices\n\n## Taffy\n\ntaffy fixture\n\n## AccessKit\n\naccesskit.dll overview only\n",
		), 0o644); err != nil {
			t.Fatal(err)
		}
		sTail := sLegacy
		sTail.Out = t.TempDir()
		tailOut, err := buildBundle(sTail, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("windows tail-section buildBundle failed: %v", err)
		}
		tailNotices := readZip(tailOut[0])["demo/THIRD-PARTY-NOTICES.txt"]
		for _, want := range []string{
			"wgpu_native.dll",
			"winpthreads",
			"Mingw-w64 runtime failure",
			"Zope Public License (ZPL) Version 2.1",
			"Copyright (c) 2009 - 2013 by the mingw-w64 project",
			"Disclaimer:",
		} {
			if !bytes.Contains(tailNotices, []byte(want)) {
				t.Fatalf("windows tail-section notices missing %q:\n%s", want, tailNotices)
			}
		}
	})

	t.Run("linux_without_wgpu_static_and_accesskit_only", func(t *testing.T) {
		dir := writeZeroWGPUFixtureRepo(t)
		t.Setenv("AMBI_WGPU_LIB", filepath.Join(t.TempDir(), "should-not-read.so"))

		// 1. Pure static binary (no wgpu, no AccessKit): omits libgcc-s1 and all .so.
		sStatic := spec{
			Target:           "linux/amd64",
			Exe:              "demo",
			Name:             "ZeroWGPU",
			Version:          "1.0.0",
			WithoutWGPU:      true,
			WithoutAccessKit: true,
			Deb:              true,
			Maintainer:       "Test <test@example.com>",
			Out:              t.TempDir(),
		}
		if err := sStatic.complete(); err != nil {
			t.Fatalf("linux static complete failed: %v", err)
		}
		outStatic, err := buildBundle(sStatic, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("linux static buildBundle failed: %v", err)
		}
		tgzRaw, err := os.ReadFile(outStatic[0])
		if err != nil {
			t.Fatal(err)
		}
		tgzFiles := readTarGz(t, tgzRaw)
		for _, forbidden := range []string{"demo-1.0.0/lib/libwgpu_native.so", "demo-1.0.0/lib/libaccesskit.so"} {
			if _, ok := tgzFiles[forbidden]; ok {
				t.Errorf("static tar.gz unexpectedly contains %s", forbidden)
			}
		}
		assertNoWGPUNotices(t, "Linux static tar.gz", []byte(tgzFiles["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"]))
		if !strings.Contains(tgzFiles["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"], "extdep tag-gated license fixture") {
			t.Fatalf("linux moduleRoots missed build-tag-gated extdep license")
		}
		debRaw, err := os.ReadFile(outStatic[1])
		if err != nil {
			t.Fatal(err)
		}
		members := readAr(t, debRaw)
		control := readTarGz(t, members["control.tar.gz"])["./control"]
		wantDependsStatic := "Depends: libc6, libx11-6, libvulkan1, libwayland-client0, libwayland-cursor0, libxkbcommon0\n"
		if !strings.Contains(control, wantDependsStatic) {
			t.Fatalf("static .deb control mismatch:\n%s", control)
		}

		// 2. Without wgpu but keeping AccessKit: omits libwgpu_native.so, retains libaccesskit.so and libgcc-s1.
		akLib := filepath.Join(dir, "libaccesskit.so")
		writeTestELF(t, akLib, elf.ET_DYN, elf.EM_X86_64)
		sAK := sStatic
		sAK.WithoutAccessKit = false
		sAK.AccessKit = akLib
		sAK.accessKitDir = dir
		sAK.Out = t.TempDir()
		if err := sAK.complete(); err != nil {
			t.Fatalf("linux accesskit-only complete failed: %v", err)
		}
		outAK, err := buildBundle(sAK, ".", "-s -w", t.TempDir())
		if err != nil {
			t.Fatalf("linux accesskit-only buildBundle failed: %v", err)
		}
		tgzAKRaw, err := os.ReadFile(outAK[0])
		if err != nil {
			t.Fatal(err)
		}
		tgzAK := readTarGz(t, tgzAKRaw)
		if _, ok := tgzAK["demo-1.0.0/lib/libwgpu_native.so"]; ok {
			t.Error("accesskit-only tar.gz unexpectedly contains libwgpu_native.so")
		}
		if _, ok := tgzAK["demo-1.0.0/lib/libaccesskit.so"]; !ok {
			t.Error("accesskit-only tar.gz missing libaccesskit.so")
		}
		assertNoWGPUNotices(t, "Linux accesskit-only", []byte(tgzAK["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"]))
		if !strings.Contains(tgzAK["demo-1.0.0/share/doc/demo/THIRD-PARTY-NOTICES.txt"], "AccessKit — LICENSE-MIT") {
			t.Error("accesskit-only notices missing AccessKit — LICENSE-MIT")
		}
		debAKRaw, err := os.ReadFile(outAK[1])
		if err != nil {
			t.Fatal(err)
		}
		controlAK := readTarGz(t, readAr(t, debAKRaw)["control.tar.gz"])["./control"]
		wantDependsAK := "Depends: libc6, libgcc-s1, libx11-6, libvulkan1, libwayland-client0, libwayland-cursor0, libxkbcommon0\n"
		if !strings.Contains(controlAK, wantDependsAK) {
			t.Fatalf("accesskit-only .deb control mismatch:\n%s", controlAK)
		}
	})
}

func TestOmitNoticeSectionRealRootNotices(t *testing.T) {
	raw, err := os.ReadFile("../../THIRD_PARTY_NOTICES.md")
	if err != nil {
		t.Fatal(err)
	}
	prod := productionNotices(raw)
	if !hasWindowsToolchainNotice(prod, "wgpu_native.dll") || !hasWindowsToolchainNotice(prod, "accesskit.dll") {
		t.Fatal("real THIRD_PARTY_NOTICES.md must carry independent GCC-exception-3.1 toolchain notices for both wgpu_native.dll and accesskit.dll")
	}

	withoutWGPU := omitNoticeSection(prod, "wgpu-native")
	for _, want := range []string{"## AccessKit", "accesskit.dll", "GCC-exception-3.1", "MinGW-w64", "ZPL-2.1", "Zope Public License (ZPL) Version 2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:"} {
		if !bytes.Contains(withoutWGPU, []byte(want)) {
			t.Errorf("without wgpu-native missing %q", want)
		}
	}
	for _, forbidden := range []string{"## wgpu-native", "wgpu_native.dll", "winpthreads", "pp-rs"} {
		if bytes.Contains(withoutWGPU, []byte(forbidden)) {
			t.Errorf("without wgpu-native unexpectedly retained %q", forbidden)
		}
	}
	if hasWindowsToolchainNotice(withoutWGPU, "wgpu_native.dll") || !hasWindowsToolchainNotice(withoutWGPU, "accesskit.dll") {
		t.Errorf("unexpected toolchain detection after omitting wgpu-native")
	}

	withoutAK := omitNoticeSection(prod, "AccessKit")
	for _, want := range []string{"## wgpu-native", "wgpu_native.dll", "GCC-exception-3.1", "ZPL-2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:"} {
		if !bytes.Contains(withoutAK, []byte(want)) {
			t.Errorf("without AccessKit missing %q", want)
		}
	}
	for _, forbidden := range []string{"## AccessKit", "accesskit.dll"} {
		if bytes.Contains(withoutAK, []byte(forbidden)) {
			t.Errorf("without AccessKit unexpectedly retained %q", forbidden)
		}
	}
	if !hasWindowsToolchainNotice(withoutAK, "wgpu_native.dll") || hasWindowsToolchainNotice(withoutAK, "accesskit.dll") {
		t.Errorf("unexpected toolchain detection after omitting AccessKit")
	}

	withoutBoth := omitNoticeSection(withoutWGPU, "AccessKit")
	for _, forbidden := range []string{"## wgpu-native", "## AccessKit", "wgpu_native.dll", "accesskit.dll", "GCC-exception-3.1", "MinGW-w64", "ZPL-2.1", "Zope Public License (ZPL) Version 2.1", "Copyright (c) 2009 - 2013 by the mingw-w64 project", "Disclaimer:"} {
		if bytes.Contains(withoutBoth, []byte(forbidden)) {
			t.Errorf("without both unexpectedly retained %q", forbidden)
		}
	}
	if hasWindowsToolchainNotice(withoutBoth, "wgpu_native.dll") || hasWindowsToolchainNotice(withoutBoth, "accesskit.dll") {
		t.Errorf("unexpected toolchain detection after omitting both")
	}
	// Cross-section masking guard: unrelated mention of wgpu_native.dll without full terms
	// alongside AccessKit's complete notice must return false for wgpu_native.dll.
	const fullZPL = "Zope Public License (ZPL) Version 2.1\nCopyright (c) 2009 - 2013 by the mingw-w64 project\nDisclaimer:"
	masked := []byte("# Notices\n\n## App\n\nmentions wgpu_native.dll\n\n## AccessKit\n\naccesskit.dll GCC-exception-3.1\n" + fullZPL + "\n")
	if hasWindowsToolchainNotice(masked, "wgpu_native.dll") {
		t.Fatal("hasWindowsToolchainNotice allowed GCC-exception-3.1 from AccessKit section to mask wgpu_native.dll")
	}
	// Incomplete same-section notice lacking ZPL-2.1 copyright/disclaimer must return false.
	incomplete := []byte("## AccessKit\r\naccesskit.dll GCC-exception-3.1\r\n")
	if hasWindowsToolchainNotice(incomplete, "accesskit.dll") {
		t.Fatal("hasWindowsToolchainNotice accepted abbreviated AccessKit notice without ZPL-2.1 terms and copyright")
	}
	// Leading "## " heading and CRLF line endings must parse cleanly without cross-section leakage.
	leadingCRLF := []byte("## AccessKit\r\naccesskit.dll GCC-exception-3.1\r\n" + strings.ReplaceAll(fullZPL, "\n", "\r\n") + "\r\n## wgpu-native\r\nwgpu_native.dll only\r\n")
	if !hasWindowsToolchainNotice(leadingCRLF, "accesskit.dll") {
		t.Fatal("hasWindowsToolchainNotice failed to match leading ## section with CRLF")
	}
	if hasWindowsToolchainNotice(leadingCRLF, "wgpu_native.dll") {
		t.Fatal("hasWindowsToolchainNotice leaked GCC-exception-3.1 from leading ## section into second section")
	}
}
