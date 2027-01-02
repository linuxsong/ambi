//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWriteReaderToRootVerifiedRefusesFIFO(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "named-pipe")
	if err := unix.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo failed: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	payload := []byte("should-not-overwrite-fifo")
	err = writeReaderToRootVerified(root, "named-pipe", bytes.NewReader(payload), sha256Hex(payload), int64(len(payload)), 0o644)
	if err == nil || !strings.Contains(err.Error(), "non-regular") {
		t.Fatalf("writeReaderToRootVerified over FIFO = %v, want non-regular refusal", err)
	}
	fi, serr := os.Lstat(fifoPath)
	if serr != nil {
		t.Fatalf("FIFO was removed or inaccessible: %v", serr)
	}
	if fi.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO was replaced with mode %v", fi.Mode())
	}
	if entries, rerr := os.ReadDir(dir); rerr != nil || len(entries) != 1 || entries[0].Name() != "named-pipe" {
		t.Fatalf("unexpected residue after FIFO refusal: %v (err=%v)", entries, rerr)
	}
}
