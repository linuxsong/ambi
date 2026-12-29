package web

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestNormalizeFSASuffixAndPlan(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"", "", false},
		{".", "", false},
		{"a", ".a", true},
		{".a", ".a", true},
		{".txt", ".txt", true},
		{"c++", ".c++", true},
		{".tar.gz", ".tar.gz", true},
		{"." + strings.Repeat("x", 15), "." + strings.Repeat("x", 15), true}, // len 16
		{"." + strings.Repeat("x", 16), "", false},                           // len 17
		{".foo-bar", "", false},
		{".foo.", "", false},
		{"foo bar", "", false},
		{".a_b", "", false},
	}
	for _, tc := range cases {
		got, ok := normalizeFSASuffix(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("normalizeFSASuffix(%q) = (%q, %t), want (%q, %t)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	plan := planAllowedSuffixes([]string{"", ".foo-bar", "txt", ".txt", ".bad,tok", "md"})
	if plan.fsaLossless {
		t.Fatal("expected fsaLossless=false when .foo-bar is present")
	}
	if plan.firstValid != ".txt" {
		t.Fatalf("firstValid = %q, want .txt", plan.firstValid)
	}
	if len(plan.fsaSuffixes) != 2 || plan.fsaSuffixes[0] != ".txt" || plan.fsaSuffixes[1] != ".md" {
		t.Fatalf("unexpected fsaSuffixes: %v", plan.fsaSuffixes)
	}
	// .bad,tok must be excluded from acceptSuffixes due to comma.
	if len(plan.acceptSuffixes) != 3 || plan.acceptSuffixes[0] != ".foo-bar" || plan.acceptSuffixes[1] != ".txt" || plan.acceptSuffixes[2] != ".md" {
		t.Fatalf("unexpected acceptSuffixes: %v", plan.acceptSuffixes)
	}

	lossless := planAllowedSuffixes([]string{"png", ".jpg"})
	if !lossless.fsaLossless || len(lossless.fsaSuffixes) != 2 {
		t.Fatalf("unexpected lossless plan: %+v", lossless)
	}
}

func TestSanitizeSaveFileName6StepsAndUTF8Budget(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		suffixes []string
		want     string
	}{
		{"empty_no_suffix", "", nil, "download"},
		{"empty_with_suffix", "", []string{".foo-bar", ".txt"}, "download.txt"},
		{"dots_only", "...", []string{".csv"}, "download.csv"},
		{"dotdot", "..", nil, "download"},
		{"unix_path", "/a/b/report", []string{"pdf"}, "report.pdf"},
		{"win_path_mixed", `C:\dir/sub\my:file*name?. . `, []string{".log"}, "myfilename.log"},
		{"keep_existing_ext", "notes.md", []string{".txt"}, "notes.md"},
		{"strip_ctrl_nul", "a\x00b\x1fc\x7fd", nil, "abcd"},
		{"dot_prefix_hidden_gets_suffix", ".hidden", []string{".txt"}, ".hidden.txt"},
		{"invalid_utf8_skipped", "ok\xffname", nil, "okname"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeSaveFileName(tc.raw, tc.suffixes)
			if got != tc.want {
				t.Fatalf("sanitizeSaveFileName(%q, %v) = %q, want %q", tc.raw, tc.suffixes, got, tc.want)
			}
			if len(got) > maxFileNameBytes || !utf8.ValidString(got) {
				t.Fatalf("invalid result: len=%d valid=%t %q", len(got), utf8.ValidString(got), got)
			}
		})
	}

	// Exact 255 / 256 byte boundary with multibyte UTF-8 + suffix budget.
	exact255 := strings.Repeat("a", 251) + ".txt"
	if got := sanitizeSaveFileName(exact255, []string{".txt"}); len(got) != 255 || got != exact255 {
		t.Fatalf("exact 255 failed: len=%d", len(got))
	}
	// 84 * 3 = 252 bytes; appending .txt (4B) would be 256B, so 1 rune must be dropped -> 249+4=253.
	cn84 := strings.Repeat("你", 84)
	gotCN := sanitizeSaveFileName(cn84, []string{".txt"})
	if !utf8.ValidString(gotCN) || len(gotCN) > 255 || !strings.HasSuffix(gotCN, ".txt") || len(gotCN) != 253 {
		t.Fatalf("multibyte budget failed: len=%d valid=%t suffix=%t", len(gotCN), utf8.ValidString(gotCN), strings.HasSuffix(gotCN, ".txt"))
	}
	// Exposed trailing space/dot after truncation must be stripped before appending suffix.
	exposed := strings.Repeat("a", 250) + "  .  b"
	gotExposed := sanitizeSaveFileName(exposed, []string{".txt"})
	if !strings.HasSuffix(gotExposed, "a.txt") || len(gotExposed) != 254 {
		t.Fatalf("exposed trailing strip failed: len=%d tail=%q", len(gotExposed), gotExposed[max(0, len(gotExposed)-10):])
	}
	// When truncation strips the original extension and leaves no byte budget for
	// the suffix, Step 6 must re-truncate the base and re-trim before appending.
	retruncateASCII := strings.Repeat("a", 255) + ".txt"
	if got := sanitizeSaveFileName(retruncateASCII, []string{".txt"}); got != strings.Repeat("a", 251)+".txt" {
		t.Fatalf("retruncate ASCII failed: len=%d tail=%q", len(got), got[max(0, len(got)-10):])
	}
	retruncateCN := strings.Repeat("你", 85) + ".txt"
	gotRetruncCN := sanitizeSaveFileName(retruncateCN, []string{".txt"})
	if !utf8.ValidString(gotRetruncCN) || len(gotRetruncCN) != 253 || gotRetruncCN != strings.Repeat("你", 83)+".txt" {
		t.Fatalf("retruncate multibyte failed: len=%d valid=%t", len(gotRetruncCN), utf8.ValidString(gotRetruncCN))
	}
	retruncateTrim := strings.Repeat("a", 249) + "  " + strings.Repeat("b", 10) + ".txt"
	gotRetruncTrim := sanitizeSaveFileName(retruncateTrim, []string{".txt"})
	if gotRetruncTrim != strings.Repeat("a", 249)+".txt" {
		t.Fatalf("retruncate trim failed: len=%d tail=%q", len(gotRetruncTrim), gotRetruncTrim[max(0, len(gotRetruncTrim)-10):])
	}
}

func TestFileStateDialogLifecycleAndCapacity(t *testing.T) {
	var sent []string
	var mu sync.Mutex
	recordSend := func(method string, _ ...any) bool {
		mu.Lock()
		sent = append(sent, method)
		mu.Unlock()
		return true
	}

	s := newWebFileState()
	s.sendHost = recordSend

	// ctx canceled precedes Directories and concurrency checks.
	var openErr error
	p1 := s.prepareOpenDialog(true, platform.OpenOptions{Directories: true}, nil, func(_ []platform.FileHandle, err error) {
		openErr = err
	})
	if !p1.immediate {
		t.Fatal("expected immediate delivery for canceled ctx")
	}
	d1, ok := s.popPendingDelivery()
	if !ok || !errors.Is(d1.err, platform.ErrCanceled) {
		t.Fatalf("canceled open delivery = (%+v, %t)", d1, ok)
	}
	_ = openErr

	// Directories=true fails closed with ErrUnsupported.
	p2 := s.prepareOpenDialog(false, platform.OpenOptions{Directories: true}, nil, func([]platform.FileHandle, error) {})
	d2, ok := s.popPendingDelivery()
	if !p2.immediate || !ok || !errors.Is(d2.err, platform.ErrUnsupported) {
		t.Fatalf("directories delivery = (%+v, %t)", d2, ok)
	}

	// Open active dialog, second concurrent open/save returns ErrUnavailable.
	p3 := s.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	if p3.immediate || p3.reqID != 1 {
		t.Fatalf("unexpected open plan: %+v", p3)
	}
	p4 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	d4, _ := s.popPendingDelivery()
	if !p4.immediate || !errors.Is(d4.err, platform.ErrUnavailable) {
		t.Fatalf("concurrent save = (%+v, %+v)", p4, d4)
	}

	// user_canceled -> (nil, nil), aborted -> (nil, ErrCanceled).
	stopCalled := 0
	s.activeDialog.stopAfterFunc = func() bool { stopCalled++; return true }
	resCancel, matched := s.settleDialogResult(webFileDialogResult{reqID: 1, kind: fileDialogOpen, errCode: FileErrUserCancel})
	if !matched || resCancel.err != nil || stopCalled != 1 {
		t.Fatalf("user_canceled = (%+v, %t, stop=%d)", resCancel, matched, stopCalled)
	}

	// Mismatched / late open result releases all remote workerFileIDs.
	sent = nil
	if _, matched := s.settleDialogResult(webFileDialogResult{
		reqID: 99, kind: fileDialogOpen, errCode: FileErrNone,
		files: []webFileHandleMeta{{workerFileID: 7}, {workerFileID: 8}},
	}); matched {
		t.Fatal("late dialog result unexpectedly matched")
	}
	if len(sent) != 2 || sent[0] != "fileRelease" || sent[1] != "fileRelease" {
		t.Fatalf("late open result did not release remote files: %v", sent)
	}

	// cap=64 succeeds; cap+1=65 rejects whole batch with ErrDataTooLarge and releases all IDs.
	p5 := s.prepareOpenDialog(false, platform.OpenOptions{Multiple: true}, nil, func([]platform.FileHandle, error) {})
	files64 := make([]webFileHandleMeta, maxFileHandles)
	for i := range files64 {
		files64[i] = webFileHandleMeta{workerFileID: uint64(i + 1), name: "f", size: 1}
	}
	del64, ok := s.settleDialogResult(webFileDialogResult{reqID: p5.reqID, kind: fileDialogOpen, errCode: FileErrNone, files: files64})
	if !ok || del64.err != nil || len(del64.handles) != maxFileHandles || s.activeHandleCount() != maxFileHandles {
		t.Fatalf("cap=64 failed: ok=%t err=%v n=%d active=%d", ok, del64.err, len(del64.handles), s.activeHandleCount())
	}

	sent = nil
	p6 := s.prepareOpenDialog(false, platform.OpenOptions{Multiple: true}, nil, func([]platform.FileHandle, error) {})
	delOver, ok := s.settleDialogResult(webFileDialogResult{
		reqID: p6.reqID, kind: fileDialogOpen, errCode: FileErrNone,
		files: []webFileHandleMeta{{workerFileID: 999}},
	})
	if !ok || !errors.Is(delOver.err, platform.ErrDataTooLarge) || len(sent) != 1 || sent[0] != "fileRelease" {
		t.Fatalf("cap+1 failed: ok=%t err=%v sent=%v", ok, delOver.err, sent)
	}
	// Save over cap also rejects and sends fileWriteAbort.
	sent = nil
	p7 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	delSaveOver, ok := s.settleDialogResult(webFileDialogResult{reqID: p7.reqID, kind: fileDialogSave, errCode: FileErrNone, hasRemoteSave: true, saveName: "x"})
	if !ok || !errors.Is(delSaveOver.err, platform.ErrDataTooLarge) || len(sent) != 1 || sent[0] != "fileWriteAbort" {
		t.Fatalf("save cap+1 failed: ok=%t err=%v sent=%v", ok, delSaveOver.err, sent)
	}

	for _, h := range del64.handles {
		if err := h.Close(); err != nil {
			t.Fatalf("handle close: %v", err)
		}
		if err := h.Close(); err != nil {
			t.Fatalf("handle close idempotent: %v", err)
		}
	}
	if s.activeHandleCount() != 0 {
		t.Fatalf("handles leaked: %d", s.activeHandleCount())
	}
}

func TestFileReadConcurrentMultipleReadersAndErrors(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), (maxFileChunkBytes*2)/16+3)
	s := newWebFileState()
	s.sendHost = func(method string, args ...any) bool {
		if method == "fileReadChunk" {
			opID := uint64(args[0].(float64))
			offset := int(args[2].(float64))
			want := int(args[3].(float64))
			go func() {
				if offset >= len(payload) {
					s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone})
					return
				}
				end := min(offset+want, len(payload))
				s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone, data: payload[offset:end]})
			}()
		}
		return true
	}

	p := s.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	del, _ := s.settleDialogResult(webFileDialogResult{
		reqID: p.reqID, kind: fileDialogOpen, errCode: FileErrNone,
		files: []webFileHandleMeta{{workerFileID: 1, name: "big.bin", mimeType: "application/octet-stream", size: int64(len(payload))}},
	})
	h := del.handles[0]
	if h.Name() != "big.bin" || h.MIMEType() != "application/octet-stream" || h.Size() != int64(len(payload)) || h.Path() != "" {
		t.Fatalf("unexpected read metadata")
	}
	if _, err := h.OpenWrite(); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("read handle OpenWrite = %v, want ErrUnsupported", err)
	}

	// Multiple concurrent OpenRead streams on the same read-only handle.
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for range 3 {
		wg.Go(func() {
			r, err := h.OpenRead()
			if err != nil {
				errs <- err
				return
			}
			defer r.Close()
			if n, err := r.Read(nil); n != 0 || err != nil {
				errs <- errors.New("Read(nil) must return (0, nil)")
				return
			}
			got, err := io.ReadAll(r)
			if err != nil {
				errs <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errs <- errors.New("payload mismatch")
			}
			if err := r.Close(); err != nil {
				errs <- err
			}
			if err := r.Close(); err != nil {
				errs <- err
			}
			if _, err := r.Read(make([]byte, 8)); !errors.Is(err, fs.ErrClosed) {
				errs <- errors.New("expected fs.ErrClosed after reader Close")
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Oversized read response is rejected as errFileIO.
	s.sendHost = func(method string, args ...any) bool {
		if method == "fileReadChunk" {
			opID := uint64(args[0].(float64))
			go s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone, data: make([]byte, 16)})
		}
		return true
	}
	r2, err := h.OpenRead()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Read(make([]byte, 4)); !errors.Is(err, errFileIO) {
		t.Fatalf("oversized read err = %v, want errFileIO", err)
	}
	_ = r2.Close()

	// Closing handle causes OpenRead/OpenWrite to return fs.ErrClosed.
	_ = h.Close()
	if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenRead after handle Close = %v", err)
	}
	if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite after handle Close = %v", err)
	}
}

func TestFileWriteChunkingCommitCloseAndAbortRaces(t *testing.T) {
	// 1. Write 0 bytes, exact 256 KiB, and 256 KiB + 1; then re-OpenWrite -> fs.ErrClosed.
	var mu sync.Mutex
	var written []byte
	var aborted []uint64
	s := newWebFileState()
	s.sendHost = func(method string, args ...any) bool {
		switch method {
		case "fileWriteOpen":
			opID := uint64(args[0].(float64))
			go s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone})
		case "fileWriteChunk":
			opID := uint64(args[0].(float64))
			chunk := append([]byte(nil), args[2].([]byte)...)
			mu.Lock()
			written = append(written, chunk...)
			mu.Unlock()
			go s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone})
		case "fileWriteCommit":
			opID := uint64(args[0].(float64))
			go s.deliverIOResult(opID, fileIOResult{errCode: FileErrNone})
		case "fileWriteAbort":
			mu.Lock()
			aborted = append(aborted, uint64(args[0].(float64)))
			mu.Unlock()
		}
		return true
	}

	p := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del, _ := s.settleDialogResult(webFileDialogResult{reqID: p.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "out.bin"})
	h := del.handle
	if h.Size() != -1 {
		t.Fatalf("write handle Size() = %d, want -1", h.Size())
	}
	if _, err := h.OpenRead(); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("write handle OpenRead = %v, want ErrUnsupported", err)
	}
	w, err := h.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	// Second OpenWrite while open returns ErrUnavailable.
	if _, err := h.OpenWrite(); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("second OpenWrite while open = %v, want ErrUnavailable", err)
	}
	if n, err := w.Write(nil); n != 0 || err != nil {
		t.Fatalf("Write(nil) = (%d, %v)", n, err)
	}
	data := bytes.Repeat([]byte{0x5a}, maxFileChunkBytes+1)
	if n, err := w.Write(data); n != len(data) || err != nil {
		t.Fatalf("Write(256KiB+1) = (%d, %v)", n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Writer.Close = %v", err)
	}
	if err := w.Close(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("second Writer.Close = %v, want fs.ErrClosed", err)
	}
	if !bytes.Equal(written, data) {
		t.Fatalf("written len=%d, want %d", len(written), len(data))
	}
	if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite after commit = %v, want fs.ErrClosed", err)
	}
	_ = h.Close()

	// 2. Closing handle directly during hStreamOpen aborts immediately and rejects Write/Close.
	aborted = nil
	p2 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del2, _ := s.settleDialogResult(webFileDialogResult{reqID: p2.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "abort.bin"})
	h2 := del2.handle
	w2, err := h2.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	abortCnt := len(aborted)
	mu.Unlock()
	if abortCnt != 1 {
		t.Fatalf("hStreamOpen handle.Close did not emit fileWriteAbort: %v", aborted)
	}
	if _, err := w2.Write([]byte("x")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("Write after handle.Close = %v, want fs.ErrClosed", err)
	}
	if err := w2.Close(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("Writer.Close after handle.Close = %v, want fs.ErrClosed", err)
	}

	// 3. Write chunk failure marks hFailed, emits abort, and defer w.Close() refuses commit.
	aborted = nil
	commitCalled := false
	s.sendHost = func(method string, args ...any) bool {
		switch method {
		case "fileWriteOpen":
			go s.deliverIOResult(uint64(args[0].(float64)), fileIOResult{errCode: FileErrNone})
		case "fileWriteChunk":
			go s.deliverIOResult(uint64(args[0].(float64)), fileIOResult{errCode: FileErrDataTooLarge})
		case "fileWriteCommit":
			commitCalled = true
		case "fileWriteAbort":
			mu.Lock()
			aborted = append(aborted, uint64(args[0].(float64)))
			mu.Unlock()
		}
		return true
	}
	p3 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del3, _ := s.settleDialogResult(webFileDialogResult{reqID: p3.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "fail.bin"})
	h3 := del3.handle
	w3, err := h3.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := w3.Write([]byte("boom")); n != 0 || !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("failed chunk = (%d, %v)", n, err)
	}
	if err := w3.Close(); !errors.Is(err, platform.ErrDataTooLarge) || commitCalled {
		t.Fatalf("defer Close after fail = %v commitCalled=%t", err, commitCalled)
	}
	_ = h3.Close()

	// 4. hOpeningWrite re-check when handle.Close() runs while OpenWrite is in flight.
	openOpCh := make(chan uint64, 1)
	s.sendHost = func(method string, args ...any) bool {
		if method == "fileWriteOpen" {
			openOpCh <- uint64(args[0].(float64))
		}
		return true
	}
	p4 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del4, _ := s.settleDialogResult(webFileDialogResult{reqID: p4.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "race.bin"})
	h4 := del4.handle
	openRes := make(chan error, 1)
	go func() {
		_, err := h4.OpenWrite()
		openRes <- err
	}()
	opOpen := <-openOpCh
	_ = h4.Close()
	s.deliverIOResult(opOpen, fileIOResult{errCode: FileErrNone})
	if err := <-openRes; !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite closed mid-flight = %v, want fs.ErrClosed", err)
	}

	// 5. hCommittingClosing: handle.Close() waits on commitDoneCh without aborting commit.
	commitOpCh := make(chan uint64, 1)
	s.sendHost = func(method string, args ...any) bool {
		switch method {
		case "fileWriteOpen":
			go s.deliverIOResult(uint64(args[0].(float64)), fileIOResult{errCode: FileErrNone})
		case "fileWriteCommit":
			commitOpCh <- uint64(args[0].(float64))
		}
		return true
	}
	p5 := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del5, _ := s.settleDialogResult(webFileDialogResult{reqID: p5.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "commit.bin"})
	h5 := del5.handle
	w5, err := h5.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	writerCloseErr := make(chan error, 1)
	go func() { writerCloseErr <- w5.Close() }()
	commitOp := <-commitOpCh

	handleCloseDone := make(chan error, 1)
	go func() { handleCloseDone <- h5.Close() }()
	handleClose2Done := make(chan error, 1)
	go func() { handleClose2Done <- h5.Close() }()

	// Give handle.Close goroutines time to wait on commitDoneCh.
	time.Sleep(15 * time.Millisecond)
	select {
	case err := <-handleCloseDone:
		t.Fatalf("handle.Close returned before commit completed: %v", err)
	default:
	}
	s.deliverIOResult(commitOp, fileIOResult{errCode: FileErrNone})
	if err := <-writerCloseErr; err != nil {
		t.Fatalf("Writer.Close during handle.Close = %v", err)
	}
	if err := <-handleCloseDone; err != nil {
		t.Fatalf("first handle.Close = %v", err)
	}
	if err := <-handleClose2Done; err != nil {
		t.Fatalf("second handle.Close = %v", err)
	}
	if s.activeHandleCount() != 0 {
		t.Fatalf("handles not cleaned after hCommittingClosing: %d", s.activeHandleCount())
	}
}

func TestFileWriteCloseAfterAbortAndHandleClose(t *testing.T) {
	// Concurrent abortAllIO -> handle.Close() vs Writer.Close() must leave handle
	// terminally closed with zero table leaks and never resurrect hCommitted.
	for range 10 {
		commitOpCh := make(chan uint64, 1)
		s := newWebFileState()
		s.sendHost = func(method string, args ...any) bool {
			switch method {
			case "fileWriteOpen":
				go s.deliverIOResult(uint64(args[0].(float64)), fileIOResult{errCode: FileErrNone})
			case "fileWriteCommit":
				commitOpCh <- uint64(args[0].(float64))
			}
			return true
		}
		p := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
		del, _ := s.settleDialogResult(webFileDialogResult{reqID: p.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "abort-commit.bin"})
		h := del.handle
		w, err := h.OpenWrite()
		if err != nil {
			t.Fatal(err)
		}
		writerDone := make(chan error, 1)
		go func() { writerDone <- w.Close() }()
		<-commitOpCh

		handleDone := make(chan error, 1)
		go func() { handleDone <- h.Close() }()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			st := h.(*webFileHandle).state
			s.mu.Unlock()
			if st == hCommittingClosing {
				break
			}
			time.Sleep(time.Millisecond)
		}
		s.abortAllIO(platform.ErrCanceled)
		if err := <-handleDone; err != nil {
			t.Fatalf("handle.Close = %v", err)
		}
		<-writerDone
		if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
			t.Fatalf("OpenRead after abort+Close = %v, want fs.ErrClosed", err)
		}
		if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
			t.Fatalf("OpenWrite after abort+Close = %v, want fs.ErrClosed", err)
		}
		if s.activeHandleCount() != 0 {
			t.Fatalf("activeHandleCount = %d, want 0", s.activeHandleCount())
		}
	}

	// Deterministic hClosed branch check: even if commit succeeds after handle
	// already reached hClosed, Writer.Close must keep hClosed and close commitDoneCh.
	commitOpCh := make(chan uint64, 1)
	s := newWebFileState()
	s.sendHost = func(method string, args ...any) bool {
		switch method {
		case "fileWriteOpen":
			go s.deliverIOResult(uint64(args[0].(float64)), fileIOResult{errCode: FileErrNone})
		case "fileWriteCommit":
			commitOpCh <- uint64(args[0].(float64))
		}
		return true
	}
	p := s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	del, _ := s.settleDialogResult(webFileDialogResult{reqID: p.reqID, kind: fileDialogSave, errCode: FileErrNone, saveName: "hclosed.bin"})
	h := del.handle.(*webFileHandle)
	w, err := h.OpenWrite()
	if err != nil {
		t.Fatal(err)
	}
	writerDone := make(chan error, 1)
	go func() { writerDone <- w.Close() }()
	commitOp := <-commitOpCh

	s.mu.Lock()
	commitDone := h.commitDoneCh
	h.state = hClosed
	h.closeClosedChLocked()
	h.removeFromTableLocked()
	s.mu.Unlock()

	s.deliverIOResult(commitOp, fileIOResult{errCode: FileErrNone})
	if err := <-writerDone; err != nil {
		t.Fatalf("Writer.Close after deterministic hClosed = %v", err)
	}
	select {
	case <-commitDone:
	default:
		t.Fatal("commitDoneCh was not closed on case hClosed")
	}
	s.mu.Lock()
	finalState := h.state
	s.mu.Unlock()
	if finalState != hClosed || s.activeHandleCount() != 0 {
		t.Fatalf("hClosed resurrected: state=%v active=%d", finalState, s.activeHandleCount())
	}
	if _, err := h.OpenRead(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenRead = %v, want fs.ErrClosed", err)
	}
	if _, err := h.OpenWrite(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("OpenWrite = %v, want fs.ErrClosed", err)
	}
}

func TestFileAbortAllIOAndSendFailure(t *testing.T) {
	// sendHost returning false while active -> ErrUnavailable; after abortAllIO -> ErrCanceled.
	s := newWebFileState()
	s.sendHost = func(string, ...any) bool { return false }
	if _, err := s.runFileIO("fileReadChunk", func(op uint64) []any { return []any{op} }, nil, nil); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("sendHost false active = %v, want ErrUnavailable", err)
	}

	// Blocked IO wakes immediately on abortAllIO (idempotent).
	started := make(chan struct{})
	s.sendHost = func(string, ...any) bool {
		close(started)
		return true
	}
	ioErrCh := make(chan error, 1)
	go func() {
		_, err := s.runFileIO("fileReadChunk", func(op uint64) []any { return []any{op} }, nil, nil)
		ioErrCh <- err
	}()
	<-started
	s.abortAllIO(platform.ErrCanceled)
	s.abortAllIO(platform.ErrUnavailable) // idempotent no-op
	if err := <-ioErrCh; !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("blocked IO after abortAllIO = %v, want ErrCanceled", err)
	}
	// Post-abort runFileIO rejects immediately inside lock.
	if _, err := s.runFileIO("fileReadChunk", func(op uint64) []any { return []any{op} }, nil, nil); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("post-abort runFileIO = %v, want ErrCanceled", err)
	}

	// sendHost false after abort favors ErrCanceled over ErrUnavailable.
	s2 := newWebFileState()
	s2.sendHost = func(string, ...any) bool {
		s2.abortAllIO(platform.ErrCanceled)
		return false
	}
	if _, err := s2.runFileIO("fileReadChunk", func(op uint64) []any { return []any{op} }, nil, nil); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("sendHost false after abort = %v, want ErrCanceled", err)
	}
}

func TestFileStreamCloseAndCancelActiveDialog(t *testing.T) {
	// Reader.Close wakes a blocked Reader.Read immediately with fs.ErrClosed.
	s := newWebFileState()
	readStarted := make(chan struct{})
	s.sendHost = func(method string, _ ...any) bool {
		if method == "fileReadChunk" {
			close(readStarted)
		}
		return true
	}
	p := s.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	del, _ := s.settleDialogResult(webFileDialogResult{
		reqID: p.reqID, kind: fileDialogOpen, errCode: FileErrNone,
		files: []webFileHandleMeta{{workerFileID: 1, name: "wait.bin", size: 100}},
	})
	h := del.handles[0]
	r, err := h.OpenRead()
	if err != nil {
		t.Fatal(err)
	}
	readErrCh := make(chan error, 1)
	go func() {
		_, err := r.Read(make([]byte, 16))
		readErrCh <- err
	}()
	<-readStarted
	_ = r.Close()
	if err := <-readErrCh; !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("blocked Read after Reader.Close = %v, want fs.ErrClosed", err)
	}
	_ = h.Close()

	// cancelActiveDialogByID and cancelRelayForWindow.
	var cancels []bool
	s.sendHost = func(method string, args ...any) bool {
		if method == "cancelFileDialog" {
			cancels = append(cancels, args[1].(bool))
		}
		return true
	}
	w1 := &stubSmokeWin{}
	w2 := &stubSmokeWin{}
	p2 := s.prepareOpenDialog(false, platform.OpenOptions{}, w1, func([]platform.FileHandle, error) {})
	s.cancelRelayForWindow(w2) // wrong window ignored
	if len(cancels) != 0 {
		t.Fatalf("wrong window sent cancel: %v", cancels)
	}
	s.cancelRelayForWindow(w1) // matching window sends relayOnly=true
	if len(cancels) != 1 || !cancels[0] {
		t.Fatalf("expected relayOnly=true cancel, got %v", cancels)
	}
	cd, ok := s.cancelActiveDialogByID(p2.reqID)
	if !ok || !errors.Is(cd.err, platform.ErrCanceled) || len(cancels) != 2 || cancels[1] {
		t.Fatalf("cancelActiveDialogByID = (%+v, %t, cancels=%v)", cd, ok, cancels)
	}

	// Exercise prepareSaveDialog canceled, non-nil parentWin, AllowedSuffixes, and push/popDialogResult FIFO.
	psCanceled := s.prepareSaveDialog(true, platform.SaveOptions{Name: "x.txt", AllowedSuffixes: []string{".txt"}}, w1, func(platform.FileHandle, error) {})
	dsCanceled, ok := s.popPendingDelivery()
	if !psCanceled.immediate || !ok || !errors.Is(dsCanceled.err, platform.ErrCanceled) {
		t.Fatalf("canceled save dialog = (%+v, %+v, %t)", psCanceled, dsCanceled, ok)
	}
	s.pushDialogResult(webFileDialogResult{reqID: 11, kind: fileDialogSave, errCode: FileErrNone})
	s.pushDialogResult(webFileDialogResult{reqID: 12, kind: fileDialogOpen, errCode: FileErrNone})
	if r1, ok := s.popDialogResult(); !ok || r1.reqID != 11 {
		t.Fatalf("popDialogResult #1 = (%+v, %t), want 11", r1, ok)
	}
	if r2, ok := s.popDialogResult(); !ok || r2.reqID != 12 {
		t.Fatalf("popDialogResult #2 = (%+v, %t), want 12", r2, ok)
	}
	if _, ok := s.popDialogResult(); ok {
		t.Fatal("expected empty dialogResults queue")
	}

	// Save with FileErrIO still aborts remote writer when hasRemoteSave is true;
	// absent hasRemoteSave sends nothing.
	var sent []string
	s.sendHost = func(method string, _ ...any) bool {
		sent = append(sent, method)
		return true
	}
	s.releaseRemoteDialogFiles(webFileDialogResult{kind: fileDialogSave, errCode: FileErrIO, hasRemoteSave: true, reqID: 42})
	if len(sent) != 1 || sent[0] != "fileWriteAbort" {
		t.Fatalf("save hasRemoteSave=true with FileErrIO did not emit fileWriteAbort: %v", sent)
	}
	sent = nil
	s.releaseRemoteDialogFiles(webFileDialogResult{kind: fileDialogSave, errCode: FileErrIO, hasRemoteSave: false, reqID: 43})
	if len(sent) != 0 {
		t.Fatalf("save hasRemoteSave=false unexpectedly sent: %v", sent)
	}

	// drainForTeardown covers activeDialog, pendingDeliveries, dialogResults, and openHandles.
	p3 := s.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	_, _ = s.settleDialogResult(webFileDialogResult{
		reqID: p3.reqID, kind: fileDialogOpen, errCode: FileErrNone,
		files: []webFileHandleMeta{{workerFileID: 55, name: "open.bin", size: 10}},
	})
	_ = s.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	s.enqueuePendingDelivery(filePendingDelivery{kind: fileDialogOpen, doneOpen: func([]platform.FileHandle, error) {}})
	s.pushDialogResult(webFileDialogResult{reqID: 77, kind: fileDialogOpen, errCode: FileErrNone})
	dels, remotes, handles := s.drainForTeardown()
	if len(dels) != 2 || len(remotes) != 1 || len(handles) != 1 {
		t.Fatalf("drainForTeardown = (dels=%d remotes=%d handles=%d)", len(dels), len(remotes), len(handles))
	}
	if s.settledDialogs != nil {
		t.Fatalf("drainForTeardown left settledDialogs populated: %v", s.settledDialogs)
	}
	for _, hh := range handles {
		_ = hh.Close()
	}

	// fileErrFromCode exhaustive mapping.
	for code, want := range map[uint8]error{
		FileErrNone:         nil,
		FileErrAborted:      platform.ErrCanceled,
		FileErrUnavailable:  platform.ErrUnavailable,
		FileErrUnsupported:  platform.ErrUnsupported,
		FileErrDataTooLarge: platform.ErrDataTooLarge,
		FileErrClosed:       fs.ErrClosed,
		FileErrIO:           errFileIO,
	} {
		if got := fileErrFromCode(code); !errors.Is(got, want) {
			t.Errorf("fileErrFromCode(%d) = %v, want %v", code, got, want)
		}
	}
}

type stubSmokeWin struct{ platform.Window }

type recordedHostCall struct {
	method string
	args   []any
}

func TestWebFileStateDuplicateSaveResultPreservesLiveWriter(t *testing.T) {
	state := newWebFileState()
	var sent []recordedHostCall
	state.sendHost = func(method string, args ...any) bool {
		sent = append(sent, recordedHostCall{method: method, args: append([]any(nil), args...)})
		return true
	}

	savePlan := state.prepareSaveDialog(false, platform.SaveOptions{Name: "dup.txt"}, nil, func(platform.FileHandle, error) {})
	saveRes := webFileDialogResult{
		reqID:         savePlan.reqID,
		kind:          fileDialogSave,
		errCode:       FileErrNone,
		hasRemoteSave: true,
		saveName:      "dup.txt",
		saveMIME:      "text/plain",
	}
	state.pushDialogResult(saveRes)
	state.pushDialogResult(saveRes)
	first, ok := state.popDialogResult()
	if !ok || first.reqID != savePlan.reqID {
		t.Fatalf("popDialogResult #1 = (%+v, %t), want reqID %d", first, ok, savePlan.reqID)
	}
	if second, ok := state.popDialogResult(); ok {
		t.Fatalf("duplicate save result unexpectedly queued: %+v", second)
	}
	del, matched := state.settleDialogResult(first)
	if !matched || del.err != nil || del.handle == nil {
		t.Fatalf("settleDialogResult = (%+v, %t), want live save handle", del, matched)
	}
	state.pushDialogResult(saveRes)
	if _, ok := state.popDialogResult(); ok {
		t.Fatal("post-settlement duplicate save result unexpectedly queued")
	}
	if _, matched := state.settleDialogResult(saveRes); matched {
		t.Fatal("duplicate save settleDialogResult unexpectedly matched")
	}
	state.releaseRemoteDialogFiles(saveRes)
	if len(sent) != 0 {
		t.Fatalf("duplicate save result emitted host calls while live: %v", sent)
	}
	if err := del.handle.Close(); err != nil {
		t.Fatalf("save handle Close: %v", err)
	}
	if len(sent) != 1 || sent[0].method != "fileWriteAbort" || len(sent[0].args) != 1 || sent[0].args[0] != float64(savePlan.reqID) {
		t.Fatalf("unused handle Close sent = %v, want [fileWriteAbort(%d)]", sent, savePlan.reqID)
	}
	sent = nil
	state.releaseRemoteDialogFiles(saveRes)
	if len(sent) != 0 {
		t.Fatalf("post-close duplicate save result re-emitted host calls: %v", sent)
	}

	openPlan := state.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	openRes := webFileDialogResult{
		reqID:   openPlan.reqID,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 501, name: "a.txt", size: 3}},
	}
	openDel, matched := state.settleDialogResult(openRes)
	if !matched || len(openDel.handles) != 1 {
		t.Fatalf("open settleDialogResult = (%+v, %t), want 1 handle", openDel, matched)
	}
	sent = nil
	state.releaseRemoteDialogFiles(openRes)
	state.releaseRemoteDialogFiles(webFileDialogResult{
		reqID:   999,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 501}, {workerFileID: 502}},
	})
	if len(sent) != 1 || sent[0].method != "fileRelease" || len(sent[0].args) != 1 || sent[0].args[0] != float64(502) {
		t.Fatalf("open live-handle protection sent = %v, want single [fileRelease(502)] without 501", sent)
	}
	_ = openDel.handles[0].Close()

	errPlan := state.prepareSaveDialog(false, platform.SaveOptions{Name: "err.txt"}, nil, func(platform.FileHandle, error) {})
	errRes := webFileDialogResult{
		reqID:         errPlan.reqID,
		kind:          fileDialogSave,
		errCode:       FileErrIO,
		hasRemoteSave: true,
		saveName:      "err.txt",
	}
	sent = nil
	errDel, matched := state.settleDialogResult(errRes)
	if !matched || !errors.Is(errDel.err, errFileIO) {
		t.Fatalf("error save settleDialogResult = (%+v, %t), want errFileIO", errDel, matched)
	}
	if len(sent) != 1 || sent[0].method != "fileWriteAbort" || len(sent[0].args) != 1 || sent[0].args[0] != float64(errPlan.reqID) {
		t.Fatalf("error save settleDialogResult sent = %v, want [fileWriteAbort(%d)]", sent, errPlan.reqID)
	}
	sent = nil
	if _, matched := state.settleDialogResult(errRes); matched {
		t.Fatal("duplicate error save settleDialogResult unexpectedly matched")
	}
	state.releaseRemoteDialogFiles(errRes)
	if len(sent) != 0 {
		t.Fatalf("duplicate error save result re-emitted host calls: %v", sent)
	}
}

func TestWebFileStateLateCleanupSettledIdempotencyAndTeardown(t *testing.T) {
	state := newWebFileState()
	var sent []recordedHostCall
	state.sendHost = func(method string, args ...any) bool {
		sent = append(sent, recordedHostCall{method: method, args: append([]any(nil), args...)})
		return true
	}

	// 1. After cancelActiveDialogByID: first late Open/Save releases remote files once; duplicate is ignored.
	openCancel := state.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	if _, ok := state.cancelActiveDialogByID(openCancel.reqID); !ok {
		t.Fatal("cancelActiveDialogByID(open) returned false")
	}
	sent = nil
	lateOpen := webFileDialogResult{
		reqID:   openCancel.reqID,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 601}, {workerFileID: 602}},
	}
	if _, matched := state.settleDialogResult(lateOpen); matched {
		t.Fatal("late canceled open unexpectedly matched")
	}
	if len(sent) != 2 || sent[0].method != "fileRelease" || sent[0].args[0] != float64(601) ||
		sent[1].method != "fileRelease" || sent[1].args[0] != float64(602) {
		t.Fatalf("first late canceled open sent = %v, want fileRelease 601,602", sent)
	}
	sent = nil
	state.pushDialogResult(lateOpen)
	if _, ok := state.popDialogResult(); ok {
		t.Fatal("duplicate late canceled open unexpectedly queued")
	}
	if _, matched := state.settleDialogResult(lateOpen); matched {
		t.Fatal("duplicate late canceled open unexpectedly matched")
	}
	state.releaseRemoteDialogFiles(lateOpen)
	if len(sent) != 0 {
		t.Fatalf("duplicate late canceled open re-emitted host calls: %v", sent)
	}

	saveCancel := state.prepareSaveDialog(false, platform.SaveOptions{Name: "c.txt"}, nil, func(platform.FileHandle, error) {})
	if _, ok := state.cancelActiveDialogByID(saveCancel.reqID); !ok {
		t.Fatal("cancelActiveDialogByID(save) returned false")
	}
	sent = nil
	lateSave := webFileDialogResult{
		reqID:         saveCancel.reqID,
		kind:          fileDialogSave,
		errCode:       FileErrNone,
		hasRemoteSave: true,
	}
	if _, matched := state.settleDialogResult(lateSave); matched {
		t.Fatal("late canceled save unexpectedly matched")
	}
	if len(sent) != 1 || sent[0].method != "fileWriteAbort" || sent[0].args[0] != float64(saveCancel.reqID) {
		t.Fatalf("first late canceled save sent = %v, want fileWriteAbort(%d)", sent, saveCancel.reqID)
	}
	sent = nil
	state.pushDialogResult(lateSave)
	state.releaseRemoteDialogFiles(lateSave)
	if len(sent) != 0 {
		t.Fatalf("duplicate late canceled save re-emitted host calls: %v", sent)
	}

	// 2. After unstarted dialog failure (activeDialog cleared without marking settled):
	//    first late Open/Save result cleans up once; duplicate is ignored.
	unstartedOpen := state.prepareOpenDialog(false, platform.OpenOptions{}, nil, func([]platform.FileHandle, error) {})
	state.activeDialog = nil
	sent = nil
	lateUnstartedOpen := webFileDialogResult{
		reqID:   unstartedOpen.reqID,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 701}},
	}
	_, _ = state.settleDialogResult(lateUnstartedOpen)
	_, _ = state.settleDialogResult(lateUnstartedOpen)
	if len(sent) != 1 || sent[0].method != "fileRelease" || sent[0].args[0] != float64(701) {
		t.Fatalf("unstarted open late cleanup sent = %v, want single fileRelease(701)", sent)
	}

	unstartedSave := state.prepareSaveDialog(false, platform.SaveOptions{}, nil, func(platform.FileHandle, error) {})
	state.activeDialog = nil
	sent = nil
	lateUnstartedSave := webFileDialogResult{
		reqID:         unstartedSave.reqID,
		kind:          fileDialogSave,
		errCode:       FileErrNone,
		hasRemoteSave: true,
	}
	_, _ = state.settleDialogResult(lateUnstartedSave)
	_, _ = state.settleDialogResult(lateUnstartedSave)
	if len(sent) != 1 || sent[0].method != "fileWriteAbort" || sent[0].args[0] != float64(unstartedSave.reqID) {
		t.Fatalf("unstarted save late cleanup sent = %v, want single fileWriteAbort(%d)", sent, unstartedSave.reqID)
	}

	// 3. After abortAllIO: pushDialogResult releases first late Open/Save once; duplicates ignored.
	state.abortAllIO(platform.ErrCanceled)
	sent = nil
	abortedOpen := webFileDialogResult{
		reqID:   801,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 8010}},
	}
	state.pushDialogResult(abortedOpen)
	state.pushDialogResult(abortedOpen)
	abortedSave := webFileDialogResult{
		reqID:         802,
		kind:          fileDialogSave,
		errCode:       FileErrNone,
		hasRemoteSave: true,
	}
	state.pushDialogResult(abortedSave)
	state.pushDialogResult(abortedSave)
	if len(sent) != 2 ||
		sent[0].method != "fileRelease" || sent[0].args[0] != float64(8010) ||
		sent[1].method != "fileWriteAbort" || sent[1].args[0] != float64(802) {
		t.Fatalf("aborted pushDialogResult cleanup sent = %v, want [fileRelease(8010) fileWriteAbort(802)]", sent)
	}

	// 4. drainForTeardown clears settledDialogs.
	if len(state.settledDialogs) == 0 {
		t.Fatal("expected settledDialogs non-empty before drainForTeardown")
	}
	_, _, _ = state.drainForTeardown()
	if state.settledDialogs != nil {
		t.Fatalf("settledDialogs not cleared by drainForTeardown: %v", state.settledDialogs)
	}
}

func TestWebFileStateConcurrentReleaseRemoteDialogFilesAndTeardownClear(t *testing.T) {
	state := newWebFileState()
	var mu sync.Mutex
	var sent []recordedHostCall
	state.sendHost = func(method string, args ...any) bool {
		mu.Lock()
		sent = append(sent, recordedHostCall{method: method, args: append([]any(nil), args...)})
		mu.Unlock()
		return true
	}
	state.abortAllIO(platform.ErrCanceled)

	const rounds = 64
	for i := range rounds {
		openReqID := uint64(1000 + i)
		openRes := webFileDialogResult{
			reqID:   openReqID,
			kind:    fileDialogOpen,
			errCode: FileErrNone,
			files:   []webFileHandleMeta{{workerFileID: 5000 + uint64(i)}},
		}
		saveReqID := uint64(2000 + i)
		saveRes := webFileDialogResult{
			reqID:         saveReqID,
			kind:          fileDialogSave,
			errCode:       FileErrNone,
			hasRemoteSave: true,
		}

		mu.Lock()
		sent = nil
		mu.Unlock()

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			<-start
			state.releaseRemoteDialogFiles(openRes)
		}()
		go func() {
			defer wg.Done()
			<-start
			state.pushDialogResult(openRes)
		}()
		go func() {
			defer wg.Done()
			<-start
			state.releaseRemoteDialogFiles(saveRes)
		}()
		go func() {
			defer wg.Done()
			<-start
			state.pushDialogResult(saveRes)
		}()
		close(start)
		wg.Wait()

		mu.Lock()
		var openReleases, saveAborts int
		for _, call := range sent {
			switch call.method {
			case "fileRelease":
				openReleases++
			case "fileWriteAbort":
				saveAborts++
			}
		}
		mu.Unlock()
		if openReleases != 1 || saveAborts != 1 {
			t.Fatalf("round %d concurrent release emitted open=%d save=%d, want 1/1", i, openReleases, saveAborts)
		}
	}

	// Teardown release clears settledDialogs AFTER releasing queued remoteResults.
	td := newWebFileState()
	var tdSent []recordedHostCall
	td.sendHost = func(method string, args ...any) bool {
		tdSent = append(tdSent, recordedHostCall{method: method, args: append([]any(nil), args...)})
		return true
	}
	td.pushDialogResult(webFileDialogResult{
		reqID:   9001,
		kind:    fileDialogOpen,
		errCode: FileErrNone,
		files:   []webFileHandleMeta{{workerFileID: 9010}},
	})
	td.pushDialogResult(webFileDialogResult{
		reqID:         9002,
		kind:          fileDialogSave,
		errCode:       FileErrNone,
		hasRemoteSave: true,
	})
	_, remotes, _ := td.drainForTeardown()
	if len(remotes) != 2 {
		t.Fatalf("drainForTeardown remotes = %d, want 2", len(remotes))
	}
	td.releaseTeardownRemoteDialogs(remotes)
	if len(tdSent) != 2 || tdSent[0].method != "fileRelease" || tdSent[1].method != "fileWriteAbort" {
		t.Fatalf("teardown remote release sent = %v, want [fileRelease fileWriteAbort]", tdSent)
	}
	if td.settledDialogs != nil {
		t.Fatalf("settledDialogs remained populated after teardown release: %v", td.settledDialogs)
	}
}

func TestWebFileStateSettledDialogsBoundedFIFOEviction(t *testing.T) {
	state := newWebFileState()

	// Register a live Save handle for reqID=1 to verify hasLiveSaveHandleLocked
	// remains authoritative regardless of settledDialogs FIFO eviction.
	state.handles = map[uint64]*webFileHandle{
		1: {
			stateRef:  &state,
			id:        1,
			mode:      fileModeWrite,
			backendID: 1,
			state:     hStreamOpen,
		},
	}

	// Fill up to exact capacity (cap = maxSettledDialogs).
	for i := uint64(1); i <= maxSettledDialogs; i++ {
		state.markDialogSettled(i, fileDialogOpen)
	}
	state.mu.Lock()
	if len(state.settledDialogs) != maxSettledDialogs || len(state.settledRing) != maxSettledDialogs || state.settledHead != 0 {
		t.Fatalf("at cap: map=%d ring=%d head=%d, want %d, %d, 0",
			len(state.settledDialogs), len(state.settledRing), state.settledHead, maxSettledDialogs, maxSettledDialogs)
	}
	if !state.isDialogDuplicateLocked(1, fileDialogOpen) || !state.isDialogDuplicateLocked(maxSettledDialogs, fileDialogOpen) {
		t.Fatal("expected oldest and newest keys marked settled at cap")
	}
	state.mu.Unlock()

	// Re-marking existing keys must be a no-op without consuming extra ring slots or evicting.
	state.markDialogSettled(1, fileDialogOpen)
	state.markDialogSettled(maxSettledDialogs, fileDialogOpen)
	state.mu.Lock()
	if len(state.settledDialogs) != maxSettledDialogs || state.settledHead != 0 || !state.isDialogDuplicateLocked(1, fileDialogOpen) {
		t.Fatalf("idempotent re-mark mutated ring: map=%d head=%d", len(state.settledDialogs), state.settledHead)
	}
	state.mu.Unlock()

	// cap + 1 triggers FIFO eviction of the oldest key (reqID=1).
	state.markDialogSettled(maxSettledDialogs+1, fileDialogOpen)
	state.mu.Lock()
	if len(state.settledDialogs) != maxSettledDialogs || len(state.settledRing) != maxSettledDialogs || state.settledHead != 1 {
		t.Fatalf("at cap+1: map=%d ring=%d head=%d, want %d, %d, 1",
			len(state.settledDialogs), len(state.settledRing), state.settledHead, maxSettledDialogs, maxSettledDialogs)
	}
	if state.isDialogDuplicateLocked(1, fileDialogOpen) {
		t.Fatal("oldest key (reqID=1, Open) was not evicted at cap+1")
	}
	if !state.isDialogDuplicateLocked(2, fileDialogOpen) || !state.isDialogDuplicateLocked(maxSettledDialogs+1, fileDialogOpen) {
		t.Fatal("expected reqID=2 and reqID=cap+1 to remain settled after eviction")
	}
	if !state.isDialogDuplicateLocked(1, fileDialogSave) {
		t.Fatal("live Save handle must remain duplicate-protected independent of settledDialogs eviction")
	}
	state.mu.Unlock()

	// Wrap around the full ring buffer and verify bounded length and exact window.
	const total = maxSettledDialogs*2 + 5
	for i := uint64(maxSettledDialogs + 2); i <= total; i++ {
		state.markDialogSettled(i, fileDialogOpen)
	}
	state.mu.Lock()
	if len(state.settledDialogs) != maxSettledDialogs || len(state.settledRing) != maxSettledDialogs || state.settledHead != 5 {
		t.Fatalf("after wrap-around: map=%d ring=%d head=%d, want %d, %d, 5",
			len(state.settledDialogs), len(state.settledRing), state.settledHead, maxSettledDialogs, maxSettledDialogs)
	}
	oldestRetained := uint64(total - maxSettledDialogs + 1)
	if state.isDialogDuplicateLocked(oldestRetained-1, fileDialogOpen) {
		t.Fatalf("key %d should have been evicted after wrap-around", oldestRetained-1)
	}
	if !state.isDialogDuplicateLocked(oldestRetained, fileDialogOpen) || !state.isDialogDuplicateLocked(total, fileDialogOpen) {
		t.Fatalf("expected [%d..%d] retained after wrap-around", oldestRetained, total)
	}
	state.mu.Unlock()

	// Teardown clears map, ring, and head so state does not leak memory.
	_, _, _ = state.drainForTeardown()
	state.mu.Lock()
	if state.settledDialogs != nil || state.settledRing != nil || state.settledHead != 0 {
		t.Fatalf("drainForTeardown did not reset settled ring: map=%v ring=%v head=%d",
			state.settledDialogs, state.settledRing, state.settledHead)
	}
	state.mu.Unlock()
}
