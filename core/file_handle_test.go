package core

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestLocalFileMetadataPathsAndDirectoryHandling(t *testing.T) {
	dir := t.TempDir()

	// Empty path and NUL-containing path are preserved verbatim and rejected on I/O.
	empty := LocalFile("")
	if empty.Name() != "" || empty.MIMEType() != "" || empty.Path() != "" || empty.Size() != -1 {
		t.Fatalf("empty LocalFile metadata = (%q, %q, %q, %d)", empty.Name(), empty.MIMEType(), empty.Path(), empty.Size())
	}
	if _, err := empty.OpenRead(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty OpenRead err = %v, want ErrInvalidInput", err)
	}
	if _, err := empty.OpenWrite(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty OpenWrite err = %v, want ErrInvalidInput", err)
	}

	nulPath := dir + string(filepath.Separator) + "bad\x00name.txt"
	nul := LocalFile(nulPath)
	if nul.Path() != nulPath || nul.Size() != -1 {
		t.Fatalf("NUL LocalFile path=%q size=%d", nul.Path(), nul.Size())
	}
	if _, err := nul.OpenRead(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("NUL OpenRead err = %v, want ErrInvalidInput", err)
	}
	if _, err := nul.OpenWrite(); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("NUL OpenWrite err = %v, want ErrInvalidInput", err)
	}

	// Leading/trailing whitespace in filename is preserved; non-NUL path is cleaned.
	spacedPath := filepath.Join(dir, "  padded name .txt")
	if err := os.WriteFile(spacedPath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := LocalFile(dir + string(filepath.Separator) + "." + string(filepath.Separator) + "  padded name .txt")
	if h.Path() != spacedPath || h.Name() != "  padded name .txt" || h.Size() != 5 {
		t.Fatalf("spaced LocalFile metadata = (%q, %q, %d)", h.Path(), h.Name(), h.Size())
	}
	if !strings.HasPrefix(h.MIMEType(), "text/plain") {
		t.Fatalf("MIMEType(.txt) = %q, want text/plain*", h.MIMEType())
	}

	noExt := LocalFile(filepath.Join(dir, "README"))
	if noExt.MIMEType() != "" || noExt.Size() != -1 {
		t.Fatalf("noExt metadata = (%q, %d)", noExt.MIMEType(), noExt.Size())
	}

	// Metadata stays readable after Close, while OpenRead/OpenWrite return fs.ErrClosed.
	if err := h.Close(); err != nil {
		t.Fatalf("first Close = %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("idempotent second Close = %v", err)
	}
	if h.Name() != "  padded name .txt" || h.Path() != spacedPath || h.Size() != 5 {
		t.Fatalf("post-Close metadata changed: (%q, %q, %d)", h.Name(), h.Path(), h.Size())
	}
	if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("post-Close OpenRead = %v, want fs.ErrClosed", err)
	}
	if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("post-Close OpenWrite = %v, want fs.ErrClosed", err)
	}

	// Directory returns Size()==-1 and ErrUnsupported for OpenRead/OpenWrite.
	dirH := LocalFile(dir)
	if dirH.Size() != -1 {
		t.Fatalf("dir Size() = %d, want -1", dirH.Size())
	}
	if _, err := dirH.OpenRead(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("dir OpenRead = %v, want ErrUnsupported", err)
	}
	if _, err := dirH.OpenWrite(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("dir OpenWrite = %v, want ErrUnsupported", err)
	}
	if err := dirH.Close(); err != nil {
		t.Fatalf("dir Close = %v", err)
	}

	// Missing file and missing parent directory return OS error.
	missing := LocalFile(filepath.Join(dir, "does-not-exist", "file.txt"))
	if _, err := missing.OpenRead(); err == nil {
		t.Fatal("missing OpenRead unexpectedly succeeded")
	}
	if _, err := missing.OpenWrite(); err == nil {
		t.Fatal("missing parent OpenWrite unexpectedly succeeded")
	}
}

func TestLocalFileOpenReadNoSelfDeadlockAndConcurrentClose(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("payload-123"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Sequential OpenRead completes cleanly with zero self-deadlock.
	h := LocalFile(p)
	rc, err := h.OpenRead()
	if err != nil {
		t.Fatalf("OpenRead failed: %v", err)
	}
	got, err := io.ReadAll(rc)
	if err != nil || string(got) != "payload-123" {
		t.Fatalf("ReadAll = (%q, %v)", got, err)
	}
	if err := rc.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Concurrent Close during os.Open window fails OpenRead deterministically with fs.ErrClosed.
	origOpen := localFileOpen
	defer func() { localFileOpen = origOpen }()
	localFileOpen = func(name string) (*os.File, error) {
		f, openErr := origOpen(name)
		if openErr == nil {
			_ = h.Close()
		}
		return f, openErr
	}
	if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenRead racing with Close = %v, want fs.ErrClosed", err)
	}

	// 3. file.Stat error after os.Open is reported cleanly.
	h2 := LocalFile(p)
	defer func() { _ = h2.Close() }()
	localFileOpen = func(name string) (*os.File, error) {
		f, openErr := origOpen(name)
		if openErr == nil {
			_ = f.Close() // force Stat() to fail
		}
		return f, openErr
	}
	if _, err := h2.OpenRead(); err == nil {
		t.Fatal("OpenRead with closed fd should fail Stat")
	}
}

func TestLocalFileConcurrentWriterCloseRenameFailAndHandleAbort(t *testing.T) {
	dir := t.TempDir()

	// 1. Successful atomic staged write + idempotent w.Close() + write-after-close returns fs.ErrClosed.
	p1 := filepath.Join(dir, "out1.txt")
	h1 := LocalFile(p1)
	w1, err := h1.OpenWrite()
	if err != nil {
		t.Fatalf("OpenWrite = %v", err)
	}
	if _, err := w1.Write([]byte("atomic-data")); err != nil {
		t.Fatal(err)
	}
	if err := w1.Close(); err != nil {
		t.Fatalf("w1.Close = %v", err)
	}
	if err := w1.Close(); err != nil {
		t.Fatalf("second w1.Close = %v, want nil", err)
	}
	if _, err := w1.Write([]byte("late")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("Write after Close = %v, want fs.ErrClosed", err)
	}
	data, err := os.ReadFile(p1)
	if err != nil || string(data) != "atomic-data" {
		t.Fatalf("committed content = (%q, %v)", data, err)
	}
	_ = h1.Close()

	// 2. Concurrent w.Close() while Rename is in progress and fails, PLUS concurrent h.Close() waiting on committing barrier,
	//    PLUS second concurrent h.Close() waiting on localFileClosingState closeDone barrier.
	p2 := filepath.Join(dir, "out2.txt")
	h2 := LocalFile(p2)
	w2, err := h2.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w2.Write([]byte("fail-me"))

	origRename := localFileRename
	defer func() { localFileRename = origRename }()
	renameEntered := make(chan struct{})
	releaseRename := make(chan struct{})
	sentinelRenameErr := errors.New("synthetic rename failure")
	localFileRename = func(oldpath, newpath string) error {
		close(renameEntered)
		<-releaseRename
		return sentinelRenameErr
	}

	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	hClose1 := make(chan error, 1)
	hClose2 := make(chan error, 1)
	w2CloseEntered := make(chan struct{})
	hClose2Entered := make(chan struct{})

	go func() { errCh1 <- w2.Close() }()
	<-renameEntered
	go func() {
		close(w2CloseEntered)
		errCh2 <- w2.Close()
	}()
	go func() { hClose1 <- h2.Close() }()
	// Wait deterministically for both w2.Close #2 to be launched and h2.Close #1
	// to enter localFileClosingState before launching concurrent h2.Close #2.
	<-w2CloseEntered
	lf2 := h2.(*localFileHandle)
	for {
		lf2.mu.Lock()
		st := lf2.state
		lf2.mu.Unlock()
		if st == localFileClosingState {
			break
		}
		runtime.Gosched()
	}
	go func() {
		close(hClose2Entered)
		hClose2 <- h2.Close()
	}()
	<-hClose2Entered

	// Neither second w2.Close nor h2.Close may finish before Rename completes!
	select {
	case e := <-errCh2:
		t.Fatalf("concurrent w2.Close returned before Rename finished: %v", e)
	case e := <-hClose1:
		t.Fatalf("h2.Close returned while writer still committing: %v", e)
	case e := <-hClose2:
		t.Fatalf("second h2.Close returned while writer still committing: %v", e)
	default:
	}

	close(releaseRename)
	e1, e2 := <-errCh1, <-errCh2
	if !errors.Is(e1, sentinelRenameErr) || !errors.Is(e2, sentinelRenameErr) {
		t.Fatalf("concurrent w.Close results = (%v, %v), want both wrapping %v", e1, e2, sentinelRenameErr)
	}
	if hc1, hc2 := <-hClose1, <-hClose2; hc1 != nil || hc2 != nil {
		t.Fatalf("concurrent h.Close results = (%v, %v), want nil", hc1, hc2)
	}
	localFileRename = origRename

	// 3. Target replaced with directory after OpenWrite -> w.Close maps to ErrUnsupported and removes temp file.
	p3 := filepath.Join(dir, "swap-to-dir")
	h3 := LocalFile(p3)
	w3, err := h3.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w3.Write([]byte("into-dir"))
	if err := os.Mkdir(p3, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := w3.Close(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Rename onto directory err = %v, want ErrUnsupported", err)
	}
	_ = h3.Close()

	// 4. h.Close() before w.Close() aborts writer and aggregates cleanup errors via errors.Join without blocking remaining writers.
	p4 := filepath.Join(dir, "aborted.txt")
	h4 := LocalFile(p4)
	w4a, err := h4.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	w4b, err := h4.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	origRemove := localFileRemove
	defer func() { localFileRemove = origRemove }()
	var removeCalls atomic.Int32
	sentinelRemoveErr := errors.New("synthetic remove error")
	localFileRemove = func(name string) error {
		n := removeCalls.Add(1)
		_ = origRemove(name)
		if n == 1 {
			return sentinelRemoveErr
		}
		return nil
	}
	closeErr := h4.Close()
	if !errors.Is(closeErr, sentinelRemoveErr) || removeCalls.Load() != 2 {
		t.Fatalf("h4.Close = %v (removeCalls=%d), want sentinelRemoveErr and 2 removes", closeErr, removeCalls.Load())
	}
	if err := w4a.Close(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("w4a.Close after h4.Close = %v, want fs.ErrClosed", err)
	}
	if err := w4b.Close(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("w4b.Close after h4.Close = %v, want fs.ErrClosed", err)
	}
	localFileRemove = origRemove

	// 4b. Linearization barrier (P1-5): while h.Close() is blocked inside
	// cleanupStagedTemp (localFileRemove), a concurrent w.Close() MUST block on
	// stagedWriterAborting until cleanup finishes, and once w.Close() returns
	// fs.ErrClosed the staged temp file MUST already be gone.
	p4b := filepath.Join(dir, "abort-barrier.txt")
	h4b := LocalFile(p4b)
	w4c, err := h4b.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	sw4c := w4c.(*localStagedWriter)
	stagedPath4b := sw4c.tmpPath
	abortRemoveEntered := make(chan struct{})
	abortRemoveRelease := make(chan struct{})
	abortWaitEntered := make(chan struct{})
	origAbortWait := localFileOnAbortWait
	defer func() { localFileOnAbortWait = origAbortWait }()
	localFileOnAbortWait = func() {
		close(abortWaitEntered)
	}
	localFileRemove = func(name string) error {
		close(abortRemoveEntered)
		<-abortRemoveRelease
		return origRemove(name)
	}
	h4bCloseDone := make(chan error, 1)
	w4cCloseDone := make(chan error, 1)
	go func() { h4bCloseDone <- h4b.Close() }()
	<-abortRemoveEntered
	go func() { w4cCloseDone <- w4c.Close() }()
	// Deterministic barrier (P2-3): wait until w4c.Close() has entered the
	// stagedWriterAborting <-done wait rather than relying on scheduling guesses.
	<-abortWaitEntered
	select {
	case err := <-w4cCloseDone:
		t.Fatalf("w4c.Close returned before staged temp cleanup finished: %v", err)
	default:
	}
	close(abortRemoveRelease)
	localFileOnAbortWait = origAbortWait
	if err := <-w4cCloseDone; !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("w4c.Close after abort barrier = %v, want fs.ErrClosed", err)
	}
	if _, statErr := os.Stat(stagedPath4b); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("staged temp file %q still exists after w.Close returned fs.ErrClosed: %v", stagedPath4b, statErr)
	}
	if err := <-h4bCloseDone; err != nil {
		t.Fatalf("h4b.Close = %v, want nil", err)
	}
	localFileRemove = origRemove

	// 5. OpenWrite racing with h.Close() after CreateTemp cleans up temp and returns fs.ErrClosed.
	p5 := filepath.Join(dir, "openwrite-race.txt")
	h5 := LocalFile(p5)
	origCreateTemp := localFileCreateTemp
	defer func() { localFileCreateTemp = origCreateTemp }()
	localFileCreateTemp = func(d, pattern string) (*os.File, error) {
		f, ce := origCreateTemp(d, pattern)
		if ce == nil {
			_ = h5.Close()
		}
		return f, ce
	}
	if _, err := h5.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite racing with Close = %v, want fs.ErrClosed", err)
	}
	localFileCreateTemp = origCreateTemp

	// 6. w.Close() winning w.mu while f.state == localFileClosingState self-aborts cleanly with fs.ErrClosed.
	p6 := filepath.Join(dir, "wclose-during-closing.txt")
	h6 := LocalFile(p6)
	w6, err := h6.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	lf6 := h6.(*localFileHandle)
	lf6.mu.Lock()
	lf6.state = localFileClosingState
	lf6.closeDone = make(chan struct{})
	lf6.mu.Unlock()
	if err := w6.Close(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("w6.Close during closing = %v, want fs.ErrClosed", err)
	}
	lf6.mu.Lock()
	lf6.state = localFileClosedState
	close(lf6.closeDone)
	lf6.mu.Unlock()

	// 7. tmp.Close() error path in commitStagedTemp joins BOTH closeErr and removeErr via errors.Join.
	p7 := filepath.Join(dir, "tmp-close-fail.txt")
	h7 := LocalFile(p7)
	w7, err := h7.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	sw7 := w7.(*localStagedWriter)
	_ = sw7.tmp.Close() // force second tmp.Close inside commitStagedTemp to fail with fs.ErrClosed
	sentinelJoinRemoveErr := errors.New("synthetic join remove failure")
	localFileRemove = func(name string) error {
		_ = origRemove(name)
		return sentinelJoinRemoveErr
	}
	w7Err := w7.Close()
	localFileRemove = origRemove
	if !errors.Is(w7Err, fs.ErrClosed) || !errors.Is(w7Err, sentinelJoinRemoveErr) {
		t.Fatalf("w7.Close joined err = %v, want both fs.ErrClosed and %v", w7Err, sentinelJoinRemoveErr)
	}
	_ = h7.Close()

	// 8. Multi-goroutine -race stress across OpenWrite, Write, w.Close, OpenRead, and h.Close.
	pRace := filepath.Join(dir, "race.txt")
	if err := os.WriteFile(pRace, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 12 {
		hr := LocalFile(pRace)
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				if w, err := hr.OpenWrite(); err == nil {
					_, _ = w.Write(bytes.Repeat([]byte("a"), 16))
					_ = w.Close()
				}
			})
		}
		wg.Go(func() {
			if rc, err := hr.OpenRead(); err == nil {
				_, _ = io.ReadAll(rc)
				_ = rc.Close()
			}
		})
		wg.Go(func() {
			_ = hr.Close()
		})
		wg.Wait()
	}

	// Verify removeStagedTemp("") no-op branch.
	if err := removeStagedTemp(""); err != nil {
		t.Fatalf("removeStagedTemp(\"\") = %v", err)
	}
}
