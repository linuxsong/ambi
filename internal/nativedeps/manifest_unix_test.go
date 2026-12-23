//go:build unix

package nativedeps

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVerifyFileExactRejectsWriterlessFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	sum := sha256.Sum256(nil)
	done := make(chan error, 1)
	go func() {
		done <- VerifyFileExact(fifo, hex.EncodeToString(sum[:]), 0)
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO VerifyFileExact err = %v, want not a regular file", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("VerifyFileExact blocked on writerless FIFO")
	}
}
