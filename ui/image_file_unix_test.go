//go:build unix

package ui

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestImageSourceRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readSourceImage(context.Background(), ImageFile(path))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("special file: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reading a special file blocked")
	}
}

func TestIconFromSVGFileRejectsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe.svg")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	show := false
	v := newView(func(*Cx) Element {
		if !show {
			return Div()
		}
		return Icon(IconFromSVGFile(path)).OnError(func(_ *Cx, err error) { done <- err })
	})
	h := headless(t, v)
	update(h, v, func() { show = true })
	select {
	case err := <-done:
		if !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("FIFO error = %v, want fs.ErrInvalid", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SVG load blocked on a FIFO without a writer")
	}
}
