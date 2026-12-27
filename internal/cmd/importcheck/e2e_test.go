//go:build !js

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempModFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunDetectsViolationsAcrossTempModule(t *testing.T) {
	root := t.TempDir()
	writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
	writeTempModFile(t, root, "agent/protocol.go", "package agent\n")
	writeTempModFile(t, root, "agent/protocol_test.go", "package agent\nimport \"testing\"\nfunc TestX(t *testing.T) {}\n")
	writeTempModFile(t, root, "internal/swrender/sw.go", "package swrender\nimport _ \"github.com/linuxsong/ambi/agent\"\n")

	var stdout, stderr bytes.Buffer
	code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"*_internal_test.go",
		"low-level internal packages must not import public packages",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout missing %q:\n%s", want, out)
		}
	}
}

func TestRunPassesCleanTempModuleWithMain(t *testing.T) {
	root := t.TempDir()
	writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
	writeTempModFile(t, root, "agent/protocol.go", "package agent\nfunc Hello() string { return \"ok\" }\n")
	writeTempModFile(t, root, "agent/protocol_test.go", "package agent_test\nimport (\n\t\"testing\"\n\t\"github.com/linuxsong/ambi/agent\"\n)\nfunc TestHello(t *testing.T) {\n\tif agent.Hello() != \"ok\" { t.Fatal(\"bad\") }\n}\n")
	writeTempModFile(t, root, "cmd/ambi-agent/main.go", "package main\nimport \"github.com/linuxsong/ambi/agent\"\nfunc main() { _ = agent.Hello() }\n")

	var stdout, stderr bytes.Buffer
	code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
}

func TestRunRejectsIOSMainMissingImport(t *testing.T) {
	root := t.TempDir()
	writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
	writeTempModFile(t, root, "agent/protocol.go", "package agent\n")
	writeTempModFile(t, root, "cmd/ambi-ios-probe/main.go", "//go:build ios && !cgo\n\npackage main\nimport _ \"github.com/linuxsong/ambi/doesnotexist\"\nfunc main() {}\n")

	var stdout, stderr bytes.Buffer
	code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "doesnotexist") {
		t.Fatalf("expected stderr to mention missing import doesnotexist:\n%s", stderr.String())
	}
}

func TestRunRejectsTaggedCgoAndCgoImportViolation(t *testing.T) {
	t.Run("cgo_ambi_dev_import_C", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "agent/protocol.go", "package agent\n")
		writeTempModFile(t, root, "internal/probe/probe.go", "//go:build cgo && ambi_dev\n\npackage probe\n/*\nint x;\n*/\nimport \"C\"\nfunc X() int { return int(C.x) }\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "ambi_dev,cgo=1") || !strings.Contains(stdout.String(), "cgo is not allowed") {
			t.Fatalf("expected ambi_dev,cgo=1 cgo violation:\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
		}
	})

	t.Run("cgo_only_import_rule_violation", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "agent/agent.go", "package agent\n")
		writeTempModFile(t, root, "internal/swrender/bad_cgo.go", "//go:build cgo\n\npackage swrender\nimport _ \"github.com/linuxsong/ambi/agent\"\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "default,cgo=1") || !strings.Contains(stdout.String(), "low-level internal packages must not import public packages") {
			t.Fatalf("expected default,cgo=1 import violation:\n%s", stdout.String())
		}
	})
}

func TestRunCoreImportRulesAcrossTempModule(t *testing.T) {
	t.Run("core_test_only_net_http_rejected", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "core/core.go", "package core\nfunc Value() int { return 1 }\n")
		writeTempModFile(t, root, "internal/testhelper/h.go", "package testhelper\nimport _ \"net/http\"\nfunc Ping() {}\n")
		writeTempModFile(t, root, "core/core_test.go", "package core\nimport (\n\t\"testing\"\n\t\"github.com/linuxsong/ambi/internal/testhelper\"\n)\nfunc TestV(t *testing.T) { testhelper.Ping() }\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "core tests must not depend on net/http or crypto/tls") {
			t.Fatalf("stdout missing core test net/http violation:\n%s", stdout.String())
		}
	})

	t.Run("core_test_only_net_url_and_core_sub_ios_allowed", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "core/core.go", "package core\nfunc Value() int { return 1 }\n")
		writeTempModFile(t, root, "core/core_test.go", "package core\nimport (\n\t\"net/url\"\n\t\"testing\"\n)\nfunc TestURL(t *testing.T) { _, _ = url.Parse(\"https://example.com\") }\n")
		writeTempModFile(t, root, "core/sub/sub.go", "package sub\nfunc OK() bool { return true }\n")
		writeTempModFile(t, root, "core/sub/sub_test.go", "package sub_test\nimport (\n\t\"net/url\"\n\t\"testing\"\n\t\"github.com/linuxsong/ambi/core/sub\"\n)\nfunc TestSub(t *testing.T) { _, _ = url.Parse(\"https://example.com\"); _ = sub.OK() }\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("run exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
	})

	t.Run("core_prod_unicode_norm_subpkg_stub_rejected", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "internal/stub/unicode/norm/sub/sub.go", "package sub\nfunc Norm() {}\n")
		writeTempModFile(t, root, "core/core.go", "package core\nimport \"github.com/linuxsong/ambi/internal/stub/unicode/norm/sub\"\nfunc Use() { sub.Norm() }\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "unicode/norm") {
			t.Fatalf("stdout missing unicode/norm violation:\n%s", stdout.String())
		}
	})

	t.Run("core_ios_test_missing_import_rejected", func(t *testing.T) {
		root := t.TempDir()
		writeTempModFile(t, root, "go.mod", "module github.com/linuxsong/ambi\n\ngo 1.27.0\n")
		writeTempModFile(t, root, "core/core.go", "package core\nfunc Value() int { return 1 }\n")
		writeTempModFile(t, root, "core/ios_missing_test.go", "//go:build ios && !cgo\n\npackage core_test\nimport _ \"github.com/linuxsong/ambi/doesnotexist\"\nimport \"testing\"\nfunc TestMissing(t *testing.T) {}\n")

		var stdout, stderr bytes.Buffer
		code := run(t.Context(), root, defaultLoadMatrix, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("run exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "doesnotexist") {
			t.Fatalf("expected stderr to mention missing import doesnotexist:\n%s", stderr.String())
		}
	})
}
