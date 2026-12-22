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
