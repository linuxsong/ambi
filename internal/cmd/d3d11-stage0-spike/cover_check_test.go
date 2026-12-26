package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildSyntheticCoverLines(t *testing.T, zeroName, skipName string) string {
	t.Helper()
	dirFS := os.DirFS(".")
	var b strings.Builder
	b.WriteString("mode: set\n")
	for _, req := range requiredCoverBranches {
		if req.name == skipName {
			continue
		}
		line, err := findAnchorLine(dirFS, req.file, req.fnName, req.anchor)
		if err != nil {
			t.Fatalf("findAnchorLine(%s): %v", req.name, err)
		}
		count := 1
		if req.name == zeroName {
			count = 0
		}
		fmt.Fprintf(&b, "github.com/linuxsong/ambi/internal/cmd/d3d11-stage0-spike/%s:%d.1,%d.20 1 %d\n",
			req.file, line, line, count)
	}
	return b.String()
}

func TestCheckCoverProfile(t *testing.T) {
	t.Run("all_required_hit", func(t *testing.T) {
		profPath := filepath.Join(t.TempDir(), "all.cov")
		if err := os.WriteFile(profPath, []byte(buildSyntheticCoverLines(t, "", "")), 0o644); err != nil {
			t.Fatalf("write profile: %v", err)
		}
		if err := checkCoverProfile(profPath, "."); err != nil {
			t.Fatalf("expected nil error when all required branches are hit, got %v", err)
		}
	})

	t.Run("zero_hit_rejected", func(t *testing.T) {
		target := requiredCoverBranches[0].name
		profPath := filepath.Join(t.TempDir(), "zero.cov")
		if err := os.WriteFile(profPath, []byte(buildSyntheticCoverLines(t, target, "")), 0o644); err != nil {
			t.Fatalf("write profile: %v", err)
		}
		err := checkCoverProfile(profPath, ".")
		if err == nil || !strings.Contains(err.Error(), "has 0 hits") {
			t.Fatalf("expected \"has 0 hits\" error for %s, got %v", target, err)
		}
	})

	t.Run("missing_line_rejected", func(t *testing.T) {
		target := requiredCoverBranches[0].name
		profPath := filepath.Join(t.TempDir(), "missing.cov")
		if err := os.WriteFile(profPath, []byte(buildSyntheticCoverLines(t, "", target)), 0o644); err != nil {
			t.Fatalf("write profile: %v", err)
		}
		err := checkCoverProfile(profPath, ".")
		if err == nil || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("expected \"not found\" error for %s, got %v", target, err)
		}
	})
}
