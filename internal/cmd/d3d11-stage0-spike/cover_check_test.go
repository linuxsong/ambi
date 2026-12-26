package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckCoverProfileRejectsZeroHit(t *testing.T) {
	dir := t.TempDir()
	profPath := filepath.Join(dir, "empty.cov")
	content := "mode: set\nhlsl_gen.go:1.1,2.1 1 0\n"
	if err := os.WriteFile(profPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write profile: %v", err)
	}
	err := checkCoverProfile(profPath, ".")
	if err == nil || (!strings.Contains(err.Error(), "not found") && !strings.Contains(err.Error(), "0 hits")) {
		t.Fatalf("expected fail-closed cover error, got %v", err)
	}
}
